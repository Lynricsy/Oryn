package share

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"log/slog"
	"maps"
	"slices"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/store/db"
	"github.com/Lynricsy/Oryn/internal/transcript"
)

// 按原文公开密钥只在主人看过清单、明确选择之后生效。清单随一个令牌发给客户端：里面是列出的值的摘要（带服务器密钥，不是明文）
// 与签名。确认时带回令牌，服务端重新扫描，只放行令牌里有的值；多出来的重新列给主人看，不会跟着一起公开。

// ackKey 是令牌适用的对象：给线程新建分享，或改某个已有的分享。
func createAck(threadID string) string { return "create/" + threadID }
func shareAck(shareID string) string   { return "share/" + shareID }

func (s *Service) signAck(subject string, body []byte) []byte {
	m := hmac.New(sha256.New, s.cfg.RoleKeySecret)
	m.Write([]byte("oryn-share-reveal-v1\x00" + subject + "\x00"))
	m.Write(body)
	return m.Sum(nil)
}

func (s *Service) sealAck(subject string, macs map[string]struct{}) string {
	var body []byte
	for _, m := range slices.Sorted(maps.Keys(macs)) {
		b, _ := hex.DecodeString(m)
		body = append(body, b...)
	}
	return base64.RawURLEncoding.EncodeToString(append(s.signAck(subject, body), body...))
}

// openAck 取出令牌里的摘要；没有令牌或令牌不对（换了对象、换了服务器密钥）时返回 nil，按没看过处理。
func (s *Service) openAck(subject string, token *string) map[string]struct{} {
	if token == nil {
		return nil
	}
	b, err := base64.RawURLEncoding.DecodeString(*token)
	if err != nil || len(b)%sha256.Size != 0 || len(b) == 0 || !hmac.Equal(b[:sha256.Size], s.signAck(subject, b[sha256.Size:])) {
		return nil
	}
	out := map[string]struct{}{}
	for b = b[sha256.Size:]; len(b) > 0; b = b[sha256.Size:] {
		out[hex.EncodeToString(b[:sha256.Size])] = struct{}{}
	}
	return out
}

// ask 把还没看过的命中连同新令牌交给主人确认；令牌包含之前看过的，再次确认时不用重看。
func (s *Service) ask(subject string, seen map[string]struct{}, r review) *ScanError {
	all := maps.Clone(r.macs)
	maps.Copy(all, seen)
	return &ScanError{Scan: r.scan, Token: s.sealAck(subject, all)}
}

func (s *Service) activeShare(ctx context.Context, id string) (db.ThreadShare, error) {
	sh, err := s.st.Q.GetThreadShare(ctx, id)
	if errors.Is(err, sql.ErrNoRows) || err == nil && sh.RevokedAt != nil {
		return sh, ErrNotFound
	}
	return sh, err
}

// Reveal 对应 `POST shares/{id}/reveal`：让已有的分享按原文公开现在的内容里列得出的密钥。没有令牌、或有令牌里没有的值时
// 返回 *ScanError。用于升级后先遮住了的旧分享。
func (s *Service) Reveal(ctx context.Context, id string, token *string) (apigen.ThreadShare, error) {
	sh, err := s.activeShare(ctx, id)
	if err != nil {
		return apigen.ThreadShare{}, err
	}
	sc, err := s.openScope(ctx, sh)
	if err != nil {
		return apigen.ThreadShare{}, err
	}
	atts, err := s.publicAttachments(ctx, sc)
	if err != nil {
		return apigen.ThreadShare{}, err
	}
	seen := s.openAck(shareAck(id), token)
	r, err := s.scan(ctx, sc, atts, seen)
	if err != nil {
		return apigen.ThreadShare{}, err
	}
	if len(r.scan.Findings) > 0 {
		return apigen.ThreadShare{}, s.ask(shareAck(id), seen, r)
	}
	return s.choose(ctx, sh, r.macs, r.total)
}

// Remask 对应 `DELETE shares/{id}/reveal`：改回全部遮住。开着的页面立即重新拉取；曾按原文公开过的计入 exposed。
func (s *Service) Remask(ctx context.Context, id string) (apigen.ThreadShare, error) {
	sh, err := s.activeShare(ctx, id)
	if err != nil {
		return apigen.ThreadShare{}, err
	}
	return s.choose(ctx, sh, nil, 0)
}

// choose 落下主人的选择：macs 是按原文公开的值，空则全部遮住。
func (s *Service) choose(ctx context.Context, sh db.ThreadShare, macs map[string]struct{}, total int) (apigen.ThreadShare, error) {
	was, err := s.maskOf(ctx, sh)
	if err != nil {
		was = nil // 读不到密钥表时照样可以改回遮住，只是数不出曾经公开的处数
	}
	if err := s.st.Tx(ctx, func(q *db.Queries) error {
		if err := q.DeleteShareAllowed(ctx, sh.ID); err != nil {
			return err
		}
		if err := saveAllowed(ctx, q, sh.ID, macs); err != nil {
			return err
		}
		return q.SetShareAllowConfirmed(ctx, db.SetShareAllowConfirmedParams{Findings: int64(total), ID: sh.ID})
	}); err != nil {
		return apigen.ThreadShare{}, err
	}
	g := &s.guard
	g.mu.Lock()
	delete(g.masks, sh.ID)
	g.gen++
	g.mu.Unlock()
	s.cards.Drop(sh.Slug)
	s.hub.ResetPublic(sh.ID)
	if err := s.recount(ctx, sh.ID, was); err != nil && !errors.Is(err, errPaused) {
		slog.Warn("分享：重新统计遮挡处数失败，等下次后台检查", "share", sh.ID, "err", err)
	}
	s.th.Publish(ctx, sh.ThreadID)
	cur, err := s.activeShare(ctx, sh.ID)
	if err != nil {
		return apigen.ThreadShare{}, err
	}
	th, err := s.getThread(ctx, sh.ThreadID)
	if err != nil {
		return apigen.ThreadShare{}, err
	}
	return s.shareAPI(ctx, cur, &th)
}

// recount 立即统计分享现在遮住的处数，不等后台检查；was 是改选择之前的规则，用来数出曾按原文公开的。
func (s *Service) recount(ctx context.Context, id string, was *mask) error {
	sh, err := s.st.Q.GetThreadShare(ctx, id)
	if err != nil {
		return err
	}
	m, err := s.maskOf(ctx, sh)
	if err != nil {
		return err
	}
	var masked, exposed int64
	upto, err := s.inspect(ctx, sh, m, was, 0, func(_ transcript.Entry, hits map[string]hit) {
		for _, h := range hits {
			masked += h.n
			if h.exposed {
				exposed += h.n
			}
		}
	})
	if err != nil {
		return err
	}
	return s.st.Q.SetShareChecked(ctx, db.SetShareCheckedParams{CheckedSeq: upto, Masked: masked, Exposed: exposed, ID: id})
}

// CodeSecretsUnreadable 是保存的密钥读不出来、没法比对时的错误码（503）：分享、导出、发布都先停下，恢复后重试即可。
const CodeSecretsUnreadable = "secrets_unreadable"
