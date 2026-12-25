package share_test

import (
	"encoding/base64"
	"errors"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/share"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	ghA = "ghp_A1b2C3d4E5f6A1b2C3d4E5f6A1b2C3d4E5f6"
	ghB = "ghp_Z9y8X7w6V5u4Z9y8X7w6V5u4Z9y8X7w6V5u4"
	ghC = "ghp_Q1q2Q3q4Q5q6Q1q2Q3q4Q5q6Q1q2Q3q4Q5q6"
)

func reveal(mode apigen.ShareMode, token string) share.CreateParams {
	p := share.CreateParams{Mode: mode, Reveal: true}
	if token != "" {
		p.AckToken = &token
	}
	return p
}

func (e *env) scanErr(_ apigen.ThreadShare, err error) *share.ScanError {
	e.t.Helper()
	var se *share.ScanError
	require.ErrorAs(e.t, err, &se)
	return se
}

func seqs(se *share.ScanError) []string {
	var out []string
	for _, f := range se.Scan.Findings {
		out = append(out, f.EntryID)
	}
	return out
}

// 缺省一次就建好，扫描规则表里的每种写法都遮住；主人马上看得到遮住几处，不再另发通知。
func TestCreateMasksByDefault(t *testing.T) {
	e := newEnv(t)
	e.reopen()
	e.put("API_KEY", keyA)
	e.now = time.Now()
	samples := []string{
		keyA, ghA, "sk-test-abcdefghijklmnopqrstuvwx0123", "AKIAABCDEFGHIJKLMNOP", "AIzaAbCdEfGhIjKlMnOpQrStUvWxYz012345678",
		"xoxb-1234567890-abcdefghij", "eyJhbGciOiJIUzI1.eyJzdWIiOiIxMjM0.SflKxwRJSMeKKF2QT4", "ows_" + strings.Repeat("a1B2c3D4", 5) + "x9Z",
		"zQ8vB3nM5kL7pR2tY4wE", "pa55-U",
		"ghp_A1b2C3d4E5f6A1b2C3d4", "github_pat_A1b2C3d4E5f6A1b2C3d4E5", // 扫描规则认得的最短写法
	}
	text := strings.Join(samples[:8], " 文字 ") + "\nAuthorization: Bearer " + samples[8] + "\npostgres://app:" + samples[9] + "@db/x\nmy_" + samples[10] + " " + samples[11] + "\nBEARER " + samples[8]
	e.thread("T-1", "标题", nil)
	e.say("T-1", "e1", "", "assistant", text, e.now.Add(-time.Minute))
	for _, mode := range []apigen.ShareMode{apigen.ShareModeSnapshot, apigen.ShareModeLive} {
		sh, err := e.svc.Create(e.ctx, "T-1", share.CreateParams{Mode: mode})
		require.NoError(t, err)
		got := e.public(sh.Slug)
		for _, v := range samples {
			assert.False(t, strings.Contains(got, v), v)
		}
		assert.Contains(t, got, " 文字 ")
		assert.Zero(t, sh.Findings)
		assert.Positive(t, sh.Protection.Masked)
	}
	require.NoError(t, e.svc.Sweep(e.ctx))
	assert.Empty(t, e.notices)
}

// 看清单与点确认之间出现的新密钥不会跟着放行：只补问新增的那条；确认之后才出现的一直遮住。
func TestRevealOnlyWhatWasListed(t *testing.T) {
	e := newEnv(t)
	e.reopen()
	e.put("API_KEY", keyA)
	e.thread("T-1", "标题", nil)
	e.say("T-1", "e1", "", "user", "甲 "+ghA+" "+keyA, shareTime.Add(-time.Hour))
	first := e.scanErr(e.svc.Create(e.ctx, "T-1", reveal(apigen.ShareModeLive, "")))
	assert.Equal(t, []string{"e1", "e1"}, seqs(first))
	raw, err := base64.RawURLEncoding.DecodeString(first.Token)
	require.NoError(t, err)
	assert.NotContains(t, first.Token+string(raw), ghA)
	assert.NotContains(t, first.Token+string(raw), keyA)

	e.say("T-1", "e2", "e1", "user", "乙 "+ghB, shareTime.Add(-time.Minute))
	second := e.scanErr(e.svc.Create(e.ctx, "T-1", reveal(apigen.ShareModeLive, first.Token)))
	assert.Equal(t, []string{"e2"}, seqs(second), "只列新增的")

	// 另一个窗口拿着旧清单确认，同样只补问新增的；拿着新清单的可以建
	assert.Equal(t, []string{"e2"}, seqs(e.scanErr(e.svc.Create(e.ctx, "T-1", reveal(apigen.ShareModeSnapshot, first.Token)))))
	sh, err := e.svc.Create(e.ctx, "T-1", reveal(apigen.ShareModeLive, second.Token))
	require.NoError(t, err)
	assert.Equal(t, 3, sh.Findings)

	e.say("T-1", "e3", "e2", "user", "丙 "+ghC, shareTime.Add(time.Minute))
	e.say("T-1", "e4", "e3", "user", "再次 "+ghA+" "+keyA, shareTime.Add(2*time.Minute))
	got := e.public(sh.Slug)
	assert.Contains(t, got, "甲 "+ghA+" "+keyA)
	assert.Contains(t, got, "乙 "+ghB)
	assert.NotContains(t, got, ghC)
	assert.Contains(t, got, "再次 "+ghA+" "+keyA, "选了按原文公开的值，之后再出现也是原文")

	// 换掉以后是另一个值，没有确认过
	e.put("API_KEY", keyB)
	e.say("T-1", "e5", "e4", "user", "新值 "+keyB, shareTime.Add(3*time.Minute))
	assert.NotContains(t, e.public(sh.Slug), keyB)

	// 同一线程的其他分享不受影响；改过的令牌、别的线程的令牌按没看过处理
	other, err := e.svc.Create(e.ctx, "T-1", share.CreateParams{Mode: apigen.ShareModeLive})
	require.NoError(t, err)
	assert.NotContains(t, e.public(other.Slug), ghA)
	assert.Len(t, seqs(e.scanErr(e.svc.Create(e.ctx, "T-1", reveal(apigen.ShareModeLive, "A"+first.Token[1:]+"AAAA")))), 5, "全部重新列出")
	e.thread("T-2", "标题", nil)
	e.say("T-2", "x1", "", "user", ghA, shareTime.Add(-time.Hour))
	assert.Len(t, seqs(e.scanErr(e.svc.Create(e.ctx, "T-2", reveal(apigen.ShareModeLive, first.Token)))), 1)
}

// 升级前的分享（没命中、点过继续、换过分支）一律先遮住，包括早先按内容推断写下的放行；只通知一次；重新确认后同一个链接恢复原文；
// 再改回遮住时开着的页面马上重拉，之前公开过的计入 exposed。
func TestOldSharesNeedConfirmAgain(t *testing.T) {
	e := newEnv(t)
	e.reopen()
	at := shareTime.Add(-time.Hour)
	e.thread("T-none", "一", nil)
	e.say("T-none", "n1", "", "user", "没有密钥", at)
	e.thread("T-ack", "二", nil)
	e.say("T-ack", "a1", "", "user", "公开的 "+ghA, at)
	e.thread("T-branch", "三", nil)
	e.say("T-branch", "b1", "", "user", "开头", at)
	e.say("T-branch", "b2", "b1", "user", "看过的 "+ghA, at)
	none, ack, br := e.share("T-none", apigen.ShareModeLive, true), e.share("T-ack", apigen.ShareModeLive, true), e.share("T-branch", apigen.ShareModeLive, true)
	e.say("T-branch", "b3", "b1", "user", "另一条分支 "+ghB, at)
	require.Contains(t, e.public(ack.Slug), ghA)
	for _, pending := range []int{1, 0} { // 刚升级；已经用推断过放行值的版本升级过
		_, err := e.st.DB.Exec(`UPDATE thread_shares SET protected_from = created_at + 1000, notified = 2, allow_pending = ?`, pending)
		require.NoError(t, err)
		e.reopen()
		for _, sh := range []apigen.ThreadShare{none, ack, br} {
			got := e.public(sh.Slug)
			assert.NotContains(t, got, ghA)
			assert.NotContains(t, got, ghB)
		}
		list, err := e.svc.List(e.ctx, "T-ack")
		require.NoError(t, err)
		assert.True(t, list[0].Protection.NeedsConfirm)
		assert.Zero(t, list[0].Findings)
	}
	require.NoError(t, e.svc.Sweep(e.ctx))
	require.NoError(t, e.svc.Sweep(e.ctx))
	var reset [][]string
	for _, n := range e.notices {
		if n.Reset {
			var ids []string
			for _, sh := range n.Shares {
				ids = append(ids, sh.ID)
			}
			slices.Sort(ids)
			reset = append(reset, ids)
		}
	}
	want := []string{ack.ID, br.ID}
	slices.Sort(want)
	assert.Equal(t, [][]string{want}, reset)

	se := e.scanErr(e.svc.Reveal(e.ctx, ack.ID, nil))
	assert.Equal(t, []string{"a1"}, seqs(se))
	e.say("T-ack", "a2", "a1", "user", "期间 "+ghB, shareTime)
	se = e.scanErr(e.svc.Reveal(e.ctx, ack.ID, &se.Token))
	assert.Equal(t, []string{"a2"}, seqs(se))
	sh, err := e.svc.Reveal(e.ctx, ack.ID, &se.Token)
	require.NoError(t, err)
	assert.False(t, sh.Protection.NeedsConfirm)
	assert.Equal(t, 2, sh.Findings)
	assert.Equal(t, ack.Slug, sh.Slug)
	assert.Contains(t, e.public(ack.Slug), ghA)
	assert.NotContains(t, e.public(br.Slug), ghA, "只对这一个分享")

	e.hub.reset = nil
	sh, err = e.svc.Remask(e.ctx, ack.ID)
	require.NoError(t, err)
	assert.Equal(t, []string{ack.ID}, e.hub.reset)
	assert.Zero(t, sh.Findings)
	assert.False(t, sh.Protection.NeedsConfirm)
	assert.Equal(t, 2, sh.Protection.Exposed)
	assert.NotContains(t, e.public(ack.Slug), ghA)
	e.reopen()
	assert.NotContains(t, e.public(ack.Slug), ghA)
}

// 一个窗口改回遮住、另一个窗口同时确认公开、访客同时在读：结束后公开的内容与记录一致，不会留下旧规则。
func TestRevealRemaskRace(t *testing.T) {
	e := newEnv(t)
	e.reopen()
	e.thread("T-1", "标题", nil)
	e.say("T-1", "e1", "", "user", ghA, shareTime.Add(-time.Hour))
	sh := e.share("T-1", apigen.ShareModeLive, true)
	se := e.scanErr(e.svc.Reveal(e.ctx, sh.ID, nil))
	for range 15 {
		var wg sync.WaitGroup
		wg.Go(func() { _, err := e.svc.Reveal(e.ctx, sh.ID, &se.Token); assert.NoError(t, err) })
		wg.Go(func() { _, err := e.svc.Remask(e.ctx, sh.ID); assert.NoError(t, err) })
		for range 3 {
			wg.Go(func() {
				page, err := e.svc.PublicEntries(e.ctx, sh.Slug, 0, 0)
				if assert.NoError(t, err) {
					page.Release()
				}
			})
		}
		wg.Wait()
		list, err := e.svc.List(e.ctx, "T-1")
		require.NoError(t, err)
		assert.Equal(t, list[0].Findings > 0, strings.Contains(e.public(sh.Slug), ghA))
	}
}

// 保存的密钥读不出来：建分享、导出、扫描文件都停下并说明是哪条；修好后原样重试即可。
func TestUnreadableSecretsStopPublishing(t *testing.T) {
	e := newEnv(t)
	e.reopen()
	e.put("API_KEY", keyA)
	e.thread("T-1", "标题", nil)
	e.say("T-1", "e1", "", "user", "值 "+keyA, shareTime.Add(-time.Hour))
	_, err := e.st.DB.Exec(`UPDATE secrets SET value_enc = x'00'`)
	require.NoError(t, err)
	e.reopen()
	calls := map[string]func() error{
		"遮住": func() error {
			_, err := e.svc.Create(e.ctx, "T-1", share.CreateParams{Mode: apigen.ShareModeSnapshot})
			return err
		},
		"原文": func() error { _, err := e.svc.Create(e.ctx, "T-1", reveal(apigen.ShareModeLive, "")); return err },
		"导出": func() error {
			_, err := e.svc.Export(e.ctx, "T-1", 0, apigen.ExportThreadParams{Format: apigen.ThreadExportMarkdown})
			return err
		},
		"文件": func() error { _, err := e.svc.ScanContent(e.ctx, map[string][]byte{"a.html": []byte("x")}); return err },
	}
	for name, call := range calls {
		var se *share.Error
		require.ErrorAs(t, call(), &se, name)
		assert.Equal(t, http.StatusServiceUnavailable, se.Status, name)
		assert.Equal(t, share.CodeSecretsUnreadable, se.Code, name)
		assert.Contains(t, se.Message, "API_KEY", name)
	}
	e.put("API_KEY", keyA)
	time.Sleep(1100 * time.Millisecond) // 失败结果沿用一秒
	for name, call := range calls {
		var se *share.Error
		if err := call(); errors.As(err, &se) {
			assert.Failf(t, "恢复后仍失败", "%s: %v", name, err)
		}
	}
}
