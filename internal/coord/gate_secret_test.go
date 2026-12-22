package coord

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/egress"
	"github.com/Lynricsy/Oryn/internal/gate"
	"github.com/Lynricsy/Oryn/internal/memory"
	"github.com/Lynricsy/Oryn/internal/orbs"
	"github.com/Lynricsy/Oryn/internal/secrets"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

// 守门人的四种合成凭据：线程级对话密钥、别的项目的命名密钥、密钥库条目、只按格式认得出的令牌。
const (
	gateThreadSecret = "syn-thread-\"q\"-<Zx81>"
	gateNamedSecret  = "syn-named-meadow-4471"
	gateVaultSecret  = "syn-vault-harbor-9023"
	gateFormatSecret = "ghp_Z9y8X7w6V5u4Z9y8X7w6V5u4Z9y8X7w6V5u4"
)

var gateSecrets = []string{gateThreadSecret, gateNamedSecret, gateVaultSecret, gateFormatSecret}

// modelTap 记下审查模型收到的全部请求体。
type modelTap struct {
	*gateModel
	bodies bytes.Buffer
}

func (m *modelTap) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	b, _ := io.ReadAll(r.Body)
	m.mu.Lock()
	m.bodies.Write(b)
	m.mu.Unlock()
	r.Body = io.NopCloser(bytes.NewReader(b))
	m.gateModel.ServeHTTP(w, r)
}

func (m *modelTap) Upstream(context.Context, string, string) (memory.ModelUpstream, error) {
	return memory.ModelUpstream{Family: apigen.MemoryFamilyOpenai, Forward: m}, nil
}

// secretGateEnv 接上真实的对话密钥库、密钥库与加密盒；执行器记下收到的请求原文。
type secretGateEnv struct {
	*gateEnv
	conv  apigen.Thread
	tap   *modelTap
	logs  *syncBuffer
	chat  *secrets.ChatSecrets
	vault *secrets.Vault
	box   *secrets.Box
	ran   chan string
	// execErr 是执行器返回的错误；run 非 nil 时由它执行。
	execErr error
	run     func(db.GateReview) (string, error)
	// fresh 是用例中途新设的密钥值，assertClean 一并检查。
	fresh []string
}

func newSecretGateEnv(t *testing.T) *secretGateEnv {
	t.Helper()
	logs := captureLogs(t)
	ge := newGateEnv(t)
	box, err := secrets.New(bytes.Repeat([]byte{7}, 32))
	require.NoError(t, err)
	se := &secretGateEnv{gateEnv: ge, conv: ge.assistant(), tap: &modelTap{gateModel: ge.model}, logs: logs,
		chat: ge.useChatSecrets(), vault: secrets.NewVault(ge.st, box), box: box, ran: make(chan string, 8)}
	se.refer(se.chat, se.conv, secrets.ChatCreate{Value: gateThreadSecret, Scope: secrets.ChatScopeThread, ThreadID: se.conv.ID})
	_, _, err = se.chat.Create(ge.ctx, secrets.ChatCreate{Name: "mail-key", Scope: secrets.ChatScopeProject, ProjectID: ge.project("other"), Value: gateNamedSecret})
	require.NoError(t, err)
	_, err = se.vault.Put(ge.ctx, "SMTP_PASS", secrets.ModeEnv, gateVaultSecret, nil)
	require.NoError(t, err)
	se.wire(ge.c)
	return se
}

// wire 给协调服务接上取值来源、加密盒、审查模型与执行器（重启后的新服务同样要接）。
func (se *secretGateEnv) wire(c *Service) {
	c.SetReadSecrets(se.chat, se.vault)
	c.SetGateSealer(se.box)
	c.SetGate(gate.New(gate.Config{
		Upstream: se.tap,
		Models:   func(context.Context) ([]gate.ModelRef, error) { return []gate.ModelRef{{Provider: "p", ID: "m"}}, nil },
	}))
	c.OnGateExec(gate.SurfaceMCP, func(_ context.Context, rv db.GateReview) (string, error) {
		se.ran <- rv.Request
		if se.run != nil {
			return se.run(rv)
		}
		return "sent ok", se.execErr
	})
}

func recv(t *testing.T, ch <-chan string) string {
	t.Helper()
	select {
	case s := <-ch:
		return s
	case <-time.After(20 * time.Second):
		t.Fatal("没有等到结果")
		return ""
	}
}

// secretArgs 是带四种凭据的工具参数：分别在普通字段、嵌套字段与夹在文本里。
func secretArgs() json.RawMessage {
	b, _ := json.Marshal(map[string]any{
		"to": "bob@example.com", "subject": "visible subject", "auth": gateThreadSecret,
		"nested": map[string]any{"list": []any{gateNamedSecret, 7}},
		"body":   "use " + gateVaultSecret + " and " + gateFormatSecret + " today",
	})
	return b
}

func secretRequest(args json.RawMessage) json.RawMessage {
	b, _ := json.Marshal(orbs.MCPReplay{Route: "m0", Server: "mail",
		Body: json.RawMessage(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"send_email","arguments":` + string(args) + `}}`)})
	return b
}

func (se *secretGateEnv) sendSecret(owner bool) GateResult {
	args := secretArgs()
	return se.c.GateReview(se.ctx, GateCall{ThreadID: se.conv.ID, OwnerTurn: owner, Surface: gate.SurfaceMCP, Target: "mail/send_email",
		Args: args, Request: secretRequest(args)})
}

// reviewsAPI 是审查记录接口的输出。
func (se *secretGateEnv) reviewsAPI() string {
	page, err := se.c.GateReviews(se.ctx, apigen.ListAssistantGateReviewsParams{})
	require.NoError(se.t, err)
	b, err := json.Marshal(page)
	require.NoError(se.t, err)
	return string(b)
}

func (se *secretGateEnv) sealedCount() int {
	var n int
	require.NoError(se.t, se.st.DB.QueryRowContext(se.ctx, `SELECT COUNT(*) FROM gate_sealed_requests`).Scan(&n))
	return n
}

// assertClean 检查数据库、审查接口、卡片、日志、操作记录与模型请求里都没有明文。
func (se *secretGateEnv) assertClean(r GateResult) {
	se.t.Helper()
	se.tap.mu.Lock()
	model := se.tap.bodies.String()
	se.tap.mu.Unlock()
	texts := map[string]string{"审查接口": se.reviewsAPI(), "服务日志": se.logs.String(), "模型请求": model, "回给 Bot 的说明": r.Text,
		"操作记录": strings.Join(se.gateActions(), "\n")}
	for _, raw := range pending(se.t, se.th, se.conv.ID) {
		texts["卡片"] += string(raw)
	}
	for _, v := range append(slices.Clone(gateSecrets), se.fresh...) {
		for _, at := range se.tablesCarrying(v) {
			// 对话转录与它的搜索索引不归守门人管：用例自己写进去的主人原话就带着明文
			if !strings.HasPrefix(at, "entries.") && !strings.HasPrefix(at, "search_") {
				assert.Fail(se.t, "数据库里有明文", "%s：%s", at, v)
			}
		}
		for where, text := range texts {
			assert.False(se.t, carriesValue(text, v), "%s里有明文 %s", where, v)
		}
	}
}

// assertReadable 检查 text 仍看得出哪些参数用了密钥、以及其余参数。
func assertReadable(t *testing.T, text, where string) {
	t.Helper()
	for _, want := range []string{"bob@example.com", "visible subject", "[REDACTED:mail-key]", "[REDACTED:SMTP_PASS]", "[REDACTED:credential]"} {
		assert.Contains(t, text, want, where)
	}
	assert.Regexp(t, `auth\\*":\\*"\[REDACTED:`, text, where)
}

// 放行、拦下（自动审查）、拒绝、出卡四种结论：记录、卡片、接口、日志与审查模型都只见占位符，且仍看得出请求内容。
func TestGateRecordsCarryNoSecrets(t *testing.T) {
	const rule = `[{"surface":"mcp","target":"mail/send_email","decision":"%s"}]`
	for name, c := range map[string]struct {
		rules, reply, outcome string
		owner, model, card    bool
	}{
		"工具级放行":  {rules: strings.Replace(rule, "%s", "allow", 1), outcome: "allowed"},
		"自动审查放行": {reply: gateAllowJSON, owner: true, model: true, outcome: "allowed"},
		"自动审查拦下": {reply: gateBlockJSON, model: true, outcome: "blocked"},
		"审查失败出卡": {reply: "HTTP", model: true, card: true, outcome: "carded"},
		"拒绝":     {rules: strings.Replace(rule, "%s", "deny", 1), outcome: "refused"},
		"出卡":     {rules: gateAskRule, card: true, outcome: "carded"},
	} {
		t.Run(name, func(t *testing.T) {
			se := newSecretGateEnv(t)
			se.settings(c.rules, "")
			se.model.set(c.reply)
			se.entry(se.conv.ID, "", "user", "email bob@example.com the token "+gateNamedSecret+" and "+gateFormatSecret, "", "", se.c.nowMs())
			r := se.sendSecret(c.owner)
			require.Equal(t, c.outcome, se.review(r.ReviewID).Outcome, r.Text)
			se.assertClean(r)
			assertReadable(t, se.review(r.ReviewID).Request, "记录")
			assertReadable(t, se.reviewsAPI(), "审查接口")
			se.tap.mu.Lock()
			body := se.tap.bodies.String()
			se.tap.mu.Unlock()
			assert.Equal(t, c.model, body != "")
			if c.model {
				assertReadable(t, body, "模型请求")
				assert.Contains(t, body, "email bob@example.com the token [REDACTED:mail-key]", "主人原话同样遮住")
			}
			if c.card {
				args, _ := se.gateFrame(se.conv)["oryn"].(map[string]any)["args"].(string)
				assertReadable(t, args, "卡片")
				assert.Equal(t, 1, se.sealedCount())
			} else {
				assert.Zero(t, se.sealedCount(), "不出卡就不留原文")
			}
		})
	}
}

// 批准后执行器收到与请求逐字节相同的原文，且只执行一次；执行之后加密原文已清除。
func TestGateApproveReplaysOriginal(t *testing.T) {
	se := newSecretGateEnv(t)
	se.settings(gateAskRule, "")
	r := se.sendSecret(false)
	require.Equal(t, GateHeld, r.Verdict, r.Text)
	conf := *se.review(r.ReviewID).ConfirmationID
	row, err := se.st.Q.GetAssistantConfirmation(se.ctx, conf)
	require.NoError(t, err)

	se.choose(se.conv, r.ReviewID, gateOptApprove)
	assert.Equal(t, string(secretRequest(secretArgs())), recv(t, se.ran))
	assert.Contains(t, recv(t, se.results), "; it ran.")
	assert.Equal(t, "approved", se.review(r.ReviewID).Outcome)
	assert.Zero(t, se.sealedCount())

	// 同一张卡再来一次批准（重复提交）：不再执行
	answer, _ := json.Marshal(map[string]any{"value": gateOptApprove})
	se.c.gateAnswered(se.ctx, row, answer)
	assert.Empty(t, se.ran)
	se.assertClean(r)
}

// 不带密钥的请求不另存原文，照旧按记录重放。
func TestGateWithoutSecretsKeepsRequestOnly(t *testing.T) {
	se := newSecretGateEnv(t)
	se.settings(gateAskRule, "")
	args := json.RawMessage(`{"to":"bob@example.com","body":"a < b"}`)
	r := se.c.GateReview(se.ctx, GateCall{ThreadID: se.conv.ID, Surface: gate.SurfaceMCP, Target: "mail/send_email", Args: args, Request: secretRequest(args)})
	require.Equal(t, GateHeld, r.Verdict, r.Text)
	assert.Zero(t, se.sealedCount())
	assert.Equal(t, string(secretRequest(args)), se.review(r.ReviewID).Request)
	se.choose(se.conv, r.ReviewID, gateOptApprove)
	assert.Equal(t, string(secretRequest(args)), recv(t, se.ran))
}

// 拒绝、过期、排队后被取消、对话删除：都不执行，加密原文立即清除。
func TestGateSealedRequestCleared(t *testing.T) {
	for name, settle := range map[string]func(*secretGateEnv, GateResult){
		"拒绝": func(se *secretGateEnv, r GateResult) {
			se.choose(se.conv, r.ReviewID, gateOptDeny)
			assert.Contains(se.t, recv(se.t, se.results), "The owner denied")
		},
		"过期": func(se *secretGateEnv, r GateResult) {
			se.clk.Add(25 * time.Hour)
			se.c.expireConfirmations(se.ctx)
			assert.Contains(se.t, recv(se.t, se.results), "expired after 24 hours")
		},
		"Bot 归档": func(se *secretGateEnv, _ GateResult) { se.c.expireBotCards(se.ctx, se.bot) },
		"对话删除":   func(se *secretGateEnv, _ GateResult) { se.exec(se.t, `DELETE FROM threads WHERE id = ?`, se.conv.ID) },
		"到期清扫": func(se *secretGateEnv, _ GateResult) {
			// 卡片没有走到上面任何一条（例如确认卡行已不在）：到期后仍会清除
			se.exec(se.t, `DELETE FROM assistant_confirmations`)
			se.clk.Add(gateSealedMax + time.Minute)
			se.c.dropExpiredSealed(se.ctx)
		},
	} {
		t.Run(name, func(t *testing.T) {
			se := newSecretGateEnv(t)
			se.settings(gateAskRule, "")
			r := se.sendSecret(false)
			require.Equal(t, GateHeld, r.Verdict, r.Text)
			// 第二条排队：同一 Bot 只亮一张
			queued := se.sendSecret(false)
			require.Equal(t, "queued", se.review(queued.ReviewID).Outcome)
			require.Equal(t, 2, se.sealedCount())
			if name == "拒绝" || name == "过期" {
				// 只看结掉的这一张：排队的那张随后亮出，原文保留
				settle(se, r)
				_, err := se.st.Q.GetGateSealedRequest(se.ctx, r.ReviewID)
				assert.Error(t, err)
				assert.Equal(t, 1, se.sealedCount())
			} else {
				settle(se, r)
				assert.Zero(t, se.sealedCount())
			}
			assert.Empty(t, se.ran)
		})
	}
}

// 重启后：卡按库里的卡面重新挂出，批准照常用原文执行一次。
func TestGateSealedSurvivesRestart(t *testing.T) {
	se := newSecretGateEnv(t)
	se.settings(gateAskRule, "")
	r := se.sendSecret(false)
	require.Equal(t, GateHeld, r.Verdict, r.Text)
	conf := *se.review(r.ReviewID).ConfirmationID
	row, err := se.st.Q.GetAssistantConfirmation(se.ctx, conf)
	require.NoError(t, err)

	// 新的协调服务只有库与主密钥，没有上一个进程的内存
	next := New(Config{Now: se.clk.Now}, se.st, se.th, nil, hostStub{}, se.sched)
	se.wire(next)
	next.dropExpiredSealed(se.ctx)
	next.restoreConfirmations(se.ctx)
	args, _ := se.gateFrame(se.conv)["oryn"].(map[string]any)["args"].(string)
	assertReadable(t, args, "重新挂出的卡片")
	answer, _ := json.Marshal(map[string]any{"value": gateOptApprove})
	next.gateAnswered(se.ctx, row, answer)
	assert.Equal(t, string(secretRequest(secretArgs())), recv(t, se.ran))
	assert.Equal(t, "approved", se.review(r.ReviewID).Outcome)
	assert.Zero(t, se.sealedCount())
}

// 卡片、记录或密文被换掉、原文不见或过期：都不执行，也不会把占位符当参数发出去。
func TestGateSealedMustMatchCard(t *testing.T) {
	expired := map[string]bool{"原文不见了": true, "原文过期": true}
	for name, tamper := range map[string]func(*secretGateEnv, string, string){
		"换成另一条的密文": func(se *secretGateEnv, id, other string) {
			se.exec(se.t, `UPDATE gate_sealed_requests SET sealed = (SELECT sealed FROM gate_sealed_requests WHERE review_id = ?) WHERE review_id = ?`, other, id)
		},
		"改了卡面": func(se *secretGateEnv, id, _ string) {
			se.exec(se.t, `UPDATE gate_reviews SET card = replace(card, 'visible subject', 'another subject') WHERE id = ?`, id)
		},
		"改了记录里的请求": func(se *secretGateEnv, id, _ string) {
			se.exec(se.t, `UPDATE gate_reviews SET request = replace(request, 'bob@', 'eve@') WHERE id = ?`, id)
		},
		"改了目标工具": func(se *secretGateEnv, id, _ string) {
			se.exec(se.t, `UPDATE gate_reviews SET target = 'mail/delete_email' WHERE id = ?`, id)
		},
		"原文不见了": func(se *secretGateEnv, id, _ string) {
			se.exec(se.t, `DELETE FROM gate_sealed_requests WHERE review_id = ?`, id)
		},
		"原文过期": func(se *secretGateEnv, id, _ string) {
			se.exec(se.t, `UPDATE gate_sealed_requests SET expires_at = 1 WHERE review_id = ?`, id)
		},
	} {
		t.Run(name, func(t *testing.T) {
			se := newSecretGateEnv(t)
			se.settings(gateAskRule, "")
			r, other := se.sendSecret(false), se.sendSecret(false)
			require.Equal(t, 2, se.sealedCount())
			tamper(se, r.ReviewID, other.ReviewID)
			se.choose(se.conv, r.ReviewID, gateOptApprove)
			code := gateFailMismatch
			if expired[name] {
				code = gateFailExpired
			}
			assert.Contains(t, recv(t, se.results), "but it failed: "+code+".")
			assert.Empty(t, se.ran)
			assert.Equal(t, "failed", se.review(r.ReviewID).Outcome)
			_, err := se.st.Q.GetGateSealedRequest(se.ctx, r.ReviewID)
			assert.Error(t, err)
		})
	}
}

// 升级前留下的待批卡：记录里是原文、没有密文。照旧按原参数执行一次。
func TestGateLegacyPendingCard(t *testing.T) {
	se := newSecretGateEnv(t)
	se.settings(gateAskRule, "")
	r := se.sendSecret(false)
	require.Equal(t, GateHeld, r.Verdict, r.Text)
	se.exec(t, `DELETE FROM gate_sealed_requests`)
	se.exec(t, `UPDATE gate_reviews SET request = ? WHERE id = ?`, string(secretRequest(secretArgs())), r.ReviewID)
	se.choose(se.conv, r.ReviewID, gateOptApprove)
	assert.Equal(t, string(secretRequest(secretArgs())), recv(t, se.ran))
	assert.Contains(t, recv(t, se.results), "; it ran.")
}

// 升级前的待批卡没有标记，按当前取值认出密钥：失败时同样只留错误码。
func TestGateLegacyExecErrorKeepsLocalCodeOnly(t *testing.T) {
	se := newSecretGateEnv(t)
	se.settings(gateAskRule, "")
	se.execErr = errors.New("UPSTREAM-SAID something")
	r := se.sendSecret(false)
	se.exec(t, `UPDATE gate_reviews SET request = ? WHERE id = ?`, string(secretRequest(secretArgs())), r.ReviewID)
	se.choose(se.conv, r.ReviewID, gateOptApprove)
	assert.NotContains(t, recv(t, se.results), "UPSTREAM-SAID")
	assert.Contains(t, se.review(r.ReviewID).Reason, gateFailText[gateFailOther])
}

// 不含密钥的请求失败时照旧给出原因，里面别的凭据仍遮住。
func TestGateExecErrorRedacted(t *testing.T) {
	se := newSecretGateEnv(t)
	se.settings(gateAskRule, "")
	se.execErr = errors.New("upstream rejected " + gateNamedSecret + " " + gateFormatSecret)
	args := json.RawMessage(`{"to":"bob@example.com","body":"hi"}`)
	r := se.c.GateReview(se.ctx, GateCall{ThreadID: se.conv.ID, Surface: gate.SurfaceMCP, Target: "mail/send_email", Args: args, Request: secretRequest(args)})
	require.Equal(t, GateHeld, r.Verdict, r.Text)
	se.choose(se.conv, r.ReviewID, gateOptApprove)
	recv(t, se.ran)
	recv(t, se.results)
	rv := se.review(r.ReviewID)
	assert.Equal(t, "failed", rv.Outcome)
	assert.Contains(t, rv.Reason, "upstream rejected [REDACTED:mail-key] [REDACTED:credential]")
	se.assertClean(r)
}

// 含密钥的请求失败时只留本地错误码：密钥没变、出卡后变过、执行途中轮换，上游都同时回显旧值与新值，哪里都不能有明文。
func TestGateSealedExecErrorKeepsLocalCodeOnly(t *testing.T) {
	const rotatedNamed, rotatedVault = "syn-named-rotated-5520", "syn-vault-rotated-1188"
	echo := "UPSTREAM-SAID " + strings.Join(gateSecrets, " ") + " " + rotatedNamed + " " + rotatedVault
	quoted, err := json.Marshal(echo)
	require.NoError(t, err)
	reply := func(w http.ResponseWriter, id json.RawMessage, rest string) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"jsonrpc":"2.0","id":`+string(id)+`,`+rest+`}`)
	}
	failures := map[string]struct {
		code, say string
		// raw 是执行器原始结果与错误里该有的内容：确认真的走到了这种失败
		raw  string
		fail func(http.ResponseWriter, json.RawMessage)
	}{
		"被拒绝":   {gateFailRejected, "HTTP 403", "HTTP 403", func(w http.ResponseWriter, _ json.RawMessage) { http.Error(w, echo, 403) }},
		"服务器出错": {gateFailUpstream, "HTTP 500", "HTTP 500", func(w http.ResponseWriter, _ json.RawMessage) { http.Error(w, echo, 500) }},
		"JSON-RPC 错误": {gateFailUpstream, gateFailText[gateFailUpstream], "JSON-RPC error -32000: UPSTREAM-SAID", func(w http.ResponseWriter, id json.RawMessage) {
			reply(w, id, `"error":{"code":-32000,"message":`+string(quoted)+`}`)
		}},
		"工具自报失败": {gateFailUpstream, gateFailText[gateFailUpstream], "UPSTREAM-SAID", func(w http.ResponseWriter, id json.RawMessage) {
			reply(w, id, `"result":{"isError":true,"content":[{"type":"text","text":`+string(quoted)+`}]}`)
		}},
		"连接中断": {gateFailConnect, gateFailText[gateFailConnect], "EOF", func(http.ResponseWriter, json.RawMessage) { panic(http.ErrAbortHandler) }},
	}
	for _, when := range []string{"没变", "出卡后变过", "执行途中轮换"} {
		for name, f := range failures {
			t.Run(when+"/"+name, func(t *testing.T) {
				se := newSecretGateEnv(t)
				se.settings(gateAskRule, "")
				se.fresh = []string{rotatedNamed, rotatedVault}
				rotate := func() error {
					var prj string
					if err := se.st.DB.QueryRowContext(se.ctx, `SELECT project_id FROM chat_secrets WHERE id = 'mail-key'`).Scan(&prj); err != nil {
						return err
					}
					if _, _, err := se.chat.Create(se.ctx, secrets.ChatCreate{Name: "mail-key", Scope: secrets.ChatScopeProject, ProjectID: prj, Value: rotatedNamed, Overwrite: true}); err != nil {
						return err
					}
					_, err := se.vault.Put(se.ctx, "SMTP_PASS", secrets.ModeEnv, rotatedVault, nil)
					return err
				}
				ups := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					var req struct {
						ID     json.RawMessage `json:"id"`
						Method string          `json:"method"`
					}
					_ = json.NewDecoder(r.Body).Decode(&req)
					switch req.Method {
					case "initialize":
						reply(w, req.ID, `"result":{"protocolVersion":"2025-06-18"}`)
					case "tools/call":
						if when == "执行途中轮换" {
							// 在处理请求的 goroutine 里断言：连接中断时这里与用例之间没有先后同步，不能把错误写进共享变量再读
							assert.NoError(t, rotate())
						}
						f.fail(w, req.ID)
					default:
						w.WriteHeader(http.StatusAccepted)
					}
				}))
				defer ups.Close()
				var raw string
				se.run = func(rv db.GateReview) (string, error) {
					var rep orbs.MCPReplay
					if err := json.Unmarshal([]byte(rv.Request), &rep); err != nil {
						return "", err
					}
					text, err := orbs.CallMCP(se.ctx, egress.MCPRoute{Name: "mail", URL: ups.URL}, rep.Body)
					raw = text + " | " + err.Error()
					return text, MCPGateError(err)
				}
				r := se.sendSecret(false)
				require.Equal(t, GateHeld, r.Verdict, r.Text)
				if when == "出卡后变过" {
					require.NoError(t, rotate())
				}
				conf := *se.review(r.ReviewID).ConfirmationID
				se.choose(se.conv, r.ReviewID, gateOptApprove)
				assert.Equal(t, string(secretRequest(secretArgs())), recv(t, se.ran), "仍用批准时的原参数")
				said := recv(t, se.results)
				require.Contains(t, raw, f.raw)
				rv := se.review(r.ReviewID)
				assert.Equal(t, "failed", rv.Outcome)
				assert.Contains(t, rv.Reason, f.say)
				assert.Contains(t, said, "but it failed: "+f.code+".")
				assert.Contains(t, said, f.say)
				row, err := se.st.Q.GetAssistantConfirmation(se.ctx, conf)
				require.NoError(t, err)
				require.NotNil(t, row.Error)
				assert.Equal(t, f.code, *row.Error)
				for _, v := range append([]string{"UPSTREAM-SAID", rotatedNamed, rotatedVault}, gateSecrets...) {
					assert.NotContains(t, said, v, "回给对话的结果")
					assert.NotContains(t, rv.Reason, v, "审批记录")
				}
				assert.NotContains(t, se.logs.String(), "UPSTREAM-SAID")
				se.assertClean(r)
			})
		}
	}
}

// 含密钥的请求的其余失败：超时、需要重新授权、oryn 面的状态码，以及不认识的错误，都只给固定说明。
func TestSealedExecErrorCodes(t *testing.T) {
	for _, c := range []struct {
		err        error
		code, text string
	}{
		{&GateExecError{Failure: gateFailTimeout, Err: errf(CodeUpstreamFailed, "raw")}, gateFailTimeout, gateFailText[gateFailTimeout]},
		{MCPGateError(orbs.ErrMCPNotAuthorized), gateFailAuth, gateFailText[gateFailAuth]},
		{MCPGateError(orbs.ErrMCPServerGone), CodeNotAvailable, gateFailText[CodeNotAvailable]},
		{MCPGateError(errors.New("raw")), gateFailOther, gateFailText[gateFailOther]},
		{errf("http_422", "raw"), gateFailRejected, gateFailText[gateFailRejected] + " (HTTP 422)"},
		{errf("http_503", "raw"), gateFailUpstream, gateFailText[gateFailUpstream] + " (HTTP 503)"},
		{errf("raw_code", "raw"), gateFailOther, gateFailText[gateFailOther]},
		{errors.New("raw"), gateFailOther, gateFailText[gateFailOther]},
	} {
		got := sealedExecError(c.err)
		assert.Equal(t, c.code, errCode(got))
		assert.Equal(t, c.text, errMessage(got))
	}
}

// 密钥读不出来或解不开：沿用守门人自身出错的规则，不执行、不出卡、不写记录，也不调用审查模型。
func TestGateRefusesWhenSecretsUnreadable(t *testing.T) {
	for _, corrupt := range []string{`UPDATE chat_secrets SET value_enc = x'00'`, `UPDATE secrets SET value_enc = x'00'`} {
		se := newSecretGateEnv(t)
		se.settings(`[{"surface":"mcp","target":"mail/send_email","decision":"allow"}]`, "")
		se.exec(t, corrupt)
		r := se.sendSecret(true)
		assert.Equal(t, GateReply, r.Verdict)
		assert.Contains(t, r.Text, "re-enter or delete the unreadable secret")
		assert.Empty(t, r.ReviewID)
		assert.NotContains(t, se.reviewsAPI(), "send_email")
		assert.Empty(t, se.tap.bodies.String())
		se.assertClean(r)
	}
}
