package coord

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log/slog"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Lynricsy/Oryn/internal/mcpprobe"
	"github.com/Lynricsy/Oryn/internal/orbs"
	"github.com/Lynricsy/Oryn/internal/redact"
	"github.com/Lynricsy/Oryn/internal/secrets"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

// 守门人不留明文密钥：判定照旧用原参数（收件人、来源、限额），写进记录、卡面、操作记录、日志与发给审查模型的内容先脱敏，
// 取值与 Space 协调者的读取脱敏同一来源（redaction.go）。
//
// 批准后要用原参数重放，而占位符反推不出原值（只按格式认出的凭据没有登记，登记过的也可能已轮换），所以含密钥、又能被
// 批准的请求另存一份加密原文（gate_sealed_requests）。附加数据绑定记录 id 与主人看到的内容，记录离开待批状态时由触发器删除。

// gateSealedMax 是加密原文的最长保留时间：卡片 24 小时过期，这里还要容下在队列里等前面的卡。
const gateSealedMax = 7 * 24 * time.Hour

// maskedGateRequest 是含密钥的请求在 gate_reviews.request 里的形式。多包一层：不认识它的旧版本读不出服务器名或操作名，
// 会按执行失败处理，而不是把占位符当参数发出去。
type maskedGateRequest struct {
	Sealed bool            `json:"sealed"`
	Masked json.RawMessage `json:"masked"`
}

// parseMaskedGateRequest 解出 request 里的脱敏请求；request 是原文（不含密钥，或升级前留下的）时 ok 为假。
func parseMaskedGateRequest(request string) (masked json.RawMessage, ok bool) {
	var m maskedGateRequest
	if json.Unmarshal([]byte(request), &m) != nil || !m.Sealed {
		return nil, false
	}
	return m.Masked, true
}

// SetGateSealer 设置加密待批请求原文的加密盒；须在服务对外可用之前调用。没有设置时含密钥的请求出不了卡。
func (s *Service) SetGateSealer(b *secrets.Box) { s.keeper.box = b }

// gateRedactor 返回守门人脱敏用的脱敏器。读库失败或任一条密钥解不开时返回错误，调用方按守门人自身出错处理：不执行，也不留记录。
func (s *Service) gateRedactor(ctx context.Context, threadID string) (*redact.Redactor, error) {
	red, _, err := s.secretRedactor(ctx, threadID)
	if err == nil {
		return red, nil
	}
	slog.Warn("coord: 读取脱敏用的密钥失败，守门人不放行", "thread", threadID, "err", err)
	if errors.Is(err, secrets.ErrUnreadable) {
		return nil, errf(CodeCoordinatorUnavailable, "a secret stored in Oryn cannot be decrypted, so the action cannot be recorded without risking exposing it; "+
			"retrying will not help: tell the owner to re-enter or delete the unreadable secret (the server log names it)")
	}
	return nil, errf(CodeCoordinatorUnavailable, "stored secrets could not be loaded, so the action cannot be recorded without risking exposing them")
}

// gateSealName 是加密原文的附加数据：记录 id 加上主人批准时所见内容（归属、目标、脱敏请求、卡面）的摘要。
func gateSealName(id, bot, thread, surface, target, fingerprint, request, card string) string {
	sum := sha256.Sum256([]byte(jsonText([]string{bot, thread, surface, target, fingerprint, request, card})))
	return "gate_request/" + id + "/" + hex.EncodeToString(sum[:])
}

// insertCardedGateReview 写入一条要出卡的记录；original 非空（请求含密钥）且卡上能批准时，同一事务里存下加密原文。
func (s *Service) insertCardedGateReview(ctx context.Context, row db.InsertGateReviewParams, original json.RawMessage) error {
	if len(original) == 0 || !gateCardApprovable(row.Card) {
		return s.st.Q.InsertGateReview(ctx, row)
	}
	if s.keeper.box == nil {
		return errf(CodeNotAvailable, "the action carries a secret, but encrypted storage for pending approvals is not available")
	}
	sealed, err := s.keeper.box.Seal(gateSealName(row.ID, row.BotID, row.ThreadID, row.Surface, row.Target, row.Fingerprint, row.Request, row.Card), original)
	if err != nil {
		return err
	}
	return s.st.Tx(ctx, func(q *db.Queries) error {
		if err := q.InsertGateReview(ctx, row); err != nil {
			return err
		}
		return q.InsertGateSealedRequest(ctx, db.InsertGateSealedRequestParams{
			ReviewID: row.ID, ThreadID: row.ThreadID, Sealed: sealed, ExpiresAt: row.CreatedAt + gateSealedMax.Milliseconds(),
		})
	})
}

// gateCardApprovable 报告卡面上有没有「批准」。
func gateCardApprovable(card string) bool {
	var c gateCardData
	return json.Unmarshal([]byte(card), &c) == nil && slices.Contains(c.Options, gateOptApprove)
}

// errGateRequestGone 表示待批请求的原文已不在或过期：只能让 Bot 重新发起。
var errGateRequestGone = errf(gateFailExpired, "the saved request is no longer available, so it was not run; the bot has to ask again")

// gateOriginal 返回记录 rv 重放用的原始请求。请求不含密钥、或是升级前留下的记录时就是 rv.Request；否则取加密原文并核对它
// 与主人看到的卡片属于同一次请求。须在记录离开待批状态之前调用（之后原文已删除）。
func (s *Service) gateOriginal(ctx context.Context, rv db.GateReview) (string, error) {
	if _, masked := parseMaskedGateRequest(rv.Request); !masked {
		return rv.Request, nil
	}
	row, err := s.st.Q.GetGateSealedRequest(ctx, rv.ID)
	if errors.Is(err, sql.ErrNoRows) || err == nil && row.ExpiresAt <= s.nowMs() {
		return "", errGateRequestGone
	}
	if err != nil {
		return "", err
	}
	if s.keeper.box == nil {
		return "", errGateRequestGone
	}
	plain, err := s.keeper.box.Open(gateSealName(rv.ID, rv.BotID, rv.ThreadID, rv.Surface, rv.Target, rv.Fingerprint, rv.Request, rv.Card), row.Sealed)
	if err != nil {
		slog.Warn("coord: 待批请求的原文与卡片对不上或解不开，不执行", "review", rv.ID, "err", err)
		return "", errf(gateFailMismatch, "the saved request does not match the card the owner approved, so it was not run")
	}
	return string(plain), nil
}

// dropExpiredSealed 清除到期仍没有结掉的加密原文（启动时与每小时的过期检查）。
func (s *Service) dropExpiredSealed(ctx context.Context) {
	if _, err := s.st.Q.DeleteExpiredGateSealedRequests(ctx, s.nowMs()); err != nil && ctx.Err() == nil {
		slog.Warn("coord: 清除过期的待批请求原文失败", "err", err)
	}
}

// maskExecError 遮掉不含密钥的请求的执行错误（仍可能带上别的凭据）；取不到密钥时只留错误码。
func (s *Service) maskExecError(ctx context.Context, threadID string, err error) string {
	red, rerr := s.gateRedactor(ctx, threadID)
	if rerr != nil {
		return errCode(err)
	}
	return red.Text(errMessage(err))
}

// 含密钥的请求重放失败时记下的错误码。上游可能在错误里回显参数，而密钥随时会被轮换（包括执行途中），按当前取值脱敏认不出
// 旧值；所以这类请求的失败只留下面这些本地判定的类别与 HTTP 状态码，上游的原文不保存、不返回、不进日志。
const (
	gateFailConnect  = "connect_failed"
	gateFailTimeout  = "timeout"
	gateFailRejected = "upstream_rejected"
	gateFailUpstream = "upstream_error"
	gateFailAuth     = "not_authorized"
	gateFailExpired  = "request_expired"
	gateFailMismatch = "request_mismatch"
	gateFailOther    = "execution_failed"
)

// gateFailText 是各错误码给主人与 Bot 看的说明；不在表里的错误一律按 gateFailOther。
var gateFailText = map[string]string{
	gateFailConnect:            "could not connect to the server, or the connection was lost before it answered",
	gateFailTimeout:            "the server did not answer in time; the action may or may not have taken effect",
	gateFailRejected:           "the server rejected the request",
	gateFailUpstream:           "the server or the tool reported an error",
	gateFailAuth:               "the server needs the owner to authorize it again",
	gateFailExpired:            errGateRequestGone.Message,
	gateFailMismatch:           "the saved request does not match the card the owner approved, so it was not run",
	gateFailOther:              "it could not be completed",
	CodeNotAvailable:           "the tool or operation is no longer available",
	CodeInvalid:                "the request is not valid",
	CodeForbidden:              "the operation is not allowed",
	CodeNotFound:               "the target was not found",
	CodeRateLimited:            "too many requests",
	CodeCoordinatorUnavailable: "a service it needs is not available",
}

// GateExecError 是执行器给出的失败：Failure 与 Status 是本地判定的类别与 HTTP 状态码（没有时为 0），Err 是带上游说明的完整错误，
// 只有不含密钥的请求才用它。
type GateExecError struct {
	Failure string
	Status  int
	Err     *Error
}

func (e *GateExecError) Error() string { return e.Err.Error() }
func (e *GateExecError) Unwrap() error { return e.Err }

// MCPGateError 把 orbs.ReplayMCP 的错误换成执行器的错误：服务器已不在配置里 → not_available，其余 → upstream_failed，并附上类别。
func MCPGateError(err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, orbs.ErrMCPServerGone) {
		return errf(CodeNotAvailable, "%s", err.Error())
	}
	out := &GateExecError{Failure: gateFailOther, Err: errf(CodeUpstreamFailed, "%s", err.Error())}
	pe, ok := errors.AsType[*mcpprobe.Error](err)
	switch {
	case errors.Is(err, orbs.ErrMCPNotAuthorized):
		out.Failure = gateFailAuth
	case errors.Is(err, orbs.ErrMCPToolFailed):
		out.Failure = gateFailUpstream
	case !ok:
	case pe.Reason == mcpprobe.ReasonConnect:
		out.Failure = gateFailConnect
	case pe.Reason == mcpprobe.ReasonTimeout:
		out.Failure = gateFailTimeout
	case pe.Reason == mcpprobe.ReasonHTTP && pe.Status/100 == 4:
		out.Failure, out.Status = gateFailRejected, pe.Status
	default:
		out.Failure, out.Status = gateFailUpstream, pe.Status
	}
	return out
}

// sealedExecError 把含密钥的请求的执行失败换成只有本地错误码、固定说明与 HTTP 状态码的错误。
func sealedExecError(err error) error {
	code, status := errCode(err), 0
	if ge, ok := errors.AsType[*GateExecError](err); ok {
		code, status = ge.Failure, ge.Status
	} else if n, ok := strings.CutPrefix(code, "http_"); ok {
		// oryn 面：REST 没给错误码时是 http_<状态码>（apiError）
		if status, _ = strconv.Atoi(n); status/100 == 4 {
			code = gateFailRejected
		} else {
			code = gateFailUpstream
		}
	}
	text, ok := gateFailText[code]
	if !ok {
		code, text = gateFailOther, gateFailText[gateFailOther]
	}
	if status != 0 {
		text += " (HTTP " + strconv.Itoa(status) + ")"
	}
	return errf(code, "%s", text)
}

// gateCarriesSecret 报告待批请求是否含密钥。recorded 是记录里的请求：出卡时认出密钥的都是脱敏形式；原文形式的（不含密钥，或
// 升级前留下的）再按当前取值看一遍，取不到密钥时当作含有。须在执行之前调用。
func (s *Service) gateCarriesSecret(ctx context.Context, threadID, recorded string) bool {
	if _, sealed := parseMaskedGateRequest(recorded); sealed {
		return true
	}
	red, err := s.gateRedactor(ctx, threadID)
	if err != nil {
		return true
	}
	_, found := red.RawJSON(json.RawMessage(recorded))
	return found
}
