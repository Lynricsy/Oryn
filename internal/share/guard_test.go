package share_test

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/share"
	"github.com/Lynricsy/Oryn/internal/store/db"
	"github.com/Lynricsy/Oryn/internal/threads"
)

const (
	keyA = "zqAlpha-7Hf3Kd9LmPq2"
	keyB = "zqBravo-Xw8Rt5Yn1Xc4"
)

func (e *env) put(name, value string) {
	e.t.Helper()
	_, err := e.vault.Put(e.ctx, name, "env", value, nil)
	require.NoError(e.t, err)
}

func withSlug(r *http.Request, slug string) *http.Request {
	rc := chi.NewRouteContext()
	rc.URLParams.Add("slug", slug)
	return r.WithContext(context.WithValue(r.Context(), chi.RouteCtxKey, rc))
}

// tip 把线程指到 seq/id。
func (e *env) tip(thread string, seq int64, id string) {
	e.t.Helper()
	_, err := e.st.DB.Exec(`UPDATE threads SET last_seq = ?, leaf_entry_id = ? WHERE id = ?`, seq, id, thread)
	require.NoError(e.t, err)
}

func (e *env) say(thread, id, parent, role, text string, at time.Time) int64 {
	e.t.Helper()
	seq := e.add(thread, "a.jsonl", id, parent, "message", msg(role, text))
	_, err := e.st.DB.Exec(`UPDATE entries SET ts = ? WHERE thread_id = ? AND seq = ?`, at.UnixMilli(), thread, seq)
	require.NoError(e.t, err)
	e.tip(thread, seq, id)
	return seq
}

func (e *env) share(thread string, mode apigen.ShareMode, reveal bool) apigen.ThreadShare {
	e.t.Helper()
	p := share.CreateParams{Mode: mode, Reveal: reveal}
	sh, err := e.svc.Create(e.ctx, thread, p)
	var se *share.ScanError
	if errors.As(err, &se) {
		p.AckToken = &se.Token
		sh, err = e.svc.Create(e.ctx, thread, p)
	}
	require.NoError(e.t, err)
	return sh
}

// public 把匿名端能读到的全部文本拼在一起：条目、元数据、`.md`、页面 meta 与视图参数。
func (e *env) public(slug string) string {
	e.t.Helper()
	var out strings.Builder
	page, err := e.svc.PublicEntries(e.ctx, slug, 0, 0)
	require.NoError(e.t, err)
	b, _ := json.Marshal(page)
	page.Release()
	out.Write(b)
	pub, err := e.svc.PublicShare(e.ctx, slug)
	require.NoError(e.t, err)
	b, _ = json.Marshal(pub)
	out.Write(b)
	spa := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = io.WriteString(w, "<html><head><title>x</title></head></html>")
	})
	for _, p := range []string{"/s/" + slug, "/s/" + slug + ".md"} {
		rec := httptest.NewRecorder()
		e.svc.PageHandler(spa).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, p, nil))
		require.Equal(e.t, http.StatusOK, rec.Code, p)
		out.WriteString(rec.Body.String())
	}
	return out.String()
}

// 建分享之后才写出的密钥，在每个匿名出口都被遮住，其余内容、顺序与主人自己看到的都不变。
func TestLiveShareMasksLaterSecrets(t *testing.T) {
	e := newEnv(t)
	e.put("API_KEY", keyA)
	e.thread("T-1", "标题", nil)
	e.say("T-1", "e1", "", "user", "开始", shareTime)
	sh := e.share("T-1", apigen.ShareModeLive, false)
	require.Zero(t, sh.Findings)
	e.say("T-1", "e2", "e1", "toolResult", "前文 "+keyA+" 后文", shareTime.Add(time.Minute))
	e.say("T-1", "e3", "e2", "assistant", "编码 "+url.QueryEscape(keyA+"/x y")+" "+base64.StdEncoding.EncodeToString([]byte("a:"+keyA))+" 截断 "+keyA[:12]+"…", shareTime.Add(time.Minute))
	_, err := e.st.DB.Exec(`UPDATE threads SET title = ? WHERE id = 'T-1'`, "看 "+keyA)
	require.NoError(t, err)

	got := e.public(sh.Slug)
	assert.NotContains(t, got, keyA)
	assert.NotContains(t, got, keyA[:12])
	assert.NotContains(t, got, base64.StdEncoding.EncodeToString([]byte("a:" + keyA))[4:20])
	assert.NotContains(t, got, "API_KEY", "占位符不带出密钥名")
	assert.Contains(t, got, "前文 [REDACTED:credential] 后文")
	page, err := e.svc.PublicEntries(e.ctx, sh.Slug, 0, 0)
	require.NoError(t, err)
	defer page.Release()
	assert.Len(t, page.Entries, 3)
	// 工具名、角色等结构字段不受影响
	assert.Contains(t, string(page.Entries[1].Payload), `"role":"toolResult"`)

	// 实时推送与补发同一规则
	req := httptest.NewRequest(http.MethodGet, "/ws", nil)
	e.svc.WSHandler().ServeHTTP(httptest.NewRecorder(), withSlug(req, sh.Slug))
	m, err := e.hub.sub.Mask()
	require.NoError(t, err)
	pushed, ok := e.hub.sub.Filter(m, threads.Entry{Seq: 9, File: "a.jsonl", EntryID: "e9", Type: "message", Payload: json.RawMessage(`{"type":"message","message":{"role":"user","content":"` + keyA + `"}}`)})
	require.True(t, ok)
	assert.NotContains(t, string(pushed.Payload), keyA)

	// 主人确认过的内容：私有数据没有被改写
	row, err := e.st.Q.ListEntriesBySeqs(e.ctx, db.ListEntriesBySeqsParams{ThreadID: "T-1", Seqs: []int64{2}})
	require.NoError(t, err)
	assert.Contains(t, string(row[0].Payload), keyA)
}

// 密钥 A 打印后换成 B、删除、随项目删除，旧内容里的 A 仍被遮住；快照与实时、分享建在打印前后都一样。数据库里不再有 A 的
// 密文。
func TestRotatedSecretsStayMasked(t *testing.T) {
	for name, retire := range map[string]func(e *env){
		"换值": func(e *env) { e.put("API_KEY", keyB) },
		"删除": func(e *env) {
			ok, err := e.vault.Delete(e.ctx, "API_KEY")
			require.NoError(e.t, err)
			require.True(e.t, ok)
		},
		"项目删除": func(e *env) {
			_, err := e.st.DB.Exec(`DELETE FROM projects WHERE id = 'prj_1'`)
			require.NoError(e.t, err)
		},
	} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t)
			if name == "项目删除" {
				_, err := e.st.DB.Exec(`INSERT INTO projects (id, name, created_at, updated_at) VALUES ('prj_1', 'p', 1, 1)`)
				require.NoError(t, err)
				_, err = e.vault.PutProject(e.ctx, "prj_1", "API_KEY", "env", keyA, true)
				require.NoError(t, err)
			} else {
				e.put("API_KEY", keyA)
			}
			e.thread("T-1", "标题", nil)
			e.say("T-1", "e1", "", "user", "开始", shareTime)
			before := e.share("T-1", apigen.ShareModeLive, false)
			e.say("T-1", "e2", "e1", "toolResult", "值 "+keyA+" 完", shareTime.Add(time.Minute))
			assert.NotContains(t, e.public(before.Slug), keyA)
			retire(e)
			// 换成指纹之前（旧密文还在暂存表里）与之后都遮得住
			assert.NotContains(t, e.public(before.Slug), keyA)
			require.NoError(t, e.svc.Sweep(e.ctx))
			assert.Contains(t, e.public(before.Slug), "值 [REDACTED:credential] 完")
			for _, mode := range []apigen.ShareMode{apigen.ShareModeLive, apigen.ShareModeSnapshot} {
				after := e.share("T-1", mode, true)
				assert.NotContains(t, e.public(after.Slug), keyA, mode)
			}
			var left int
			require.NoError(t, e.st.DB.QueryRow(`SELECT COUNT(*) FROM retired_secret_values`).Scan(&left))
			assert.Zero(t, left)
			rep, err := e.svc.Protection(e.ctx, before.ID)
			require.NoError(t, err)
			require.Len(t, rep.Items, 1)
			assert.Equal(t, apigen.ShareProtectionItemKindRetired, rep.Items[0].Kind)
		})
	}
}

// 快照建好之后才加入密钥表的值：读取时遮住，并报告它曾以明文公开过，只通知一次。
func TestSecretAddedAfterSharing(t *testing.T) {
	for _, mode := range []apigen.ShareMode{apigen.ShareModeSnapshot, apigen.ShareModeLive} {
		t.Run(string(mode), func(t *testing.T) {
			e := newEnv(t)
			e.thread("T-1", "标题", nil)
			e.say("T-1", "e1", "", "user", "值 "+keyA, shareTime.Add(-time.Minute))
			sh := e.share("T-1", mode, false)
			require.NoError(t, e.svc.Sweep(e.ctx))
			assert.Contains(t, e.public(sh.Slug), keyA, "还不是已知密钥")
			assert.Empty(t, e.notices)
			e.put("API_KEY", keyA)
			assert.NotContains(t, e.public(sh.Slug), keyA)
			require.NoError(t, e.svc.Sweep(e.ctx))
			require.NoError(t, e.svc.Sweep(e.ctx))
			require.Len(t, e.notices, 1)
			assert.True(t, e.notices[0].Exposed)
			assert.Equal(t, []string{sh.ID}, e.hub.reset, "开着的页面重新拉取")
			list, err := e.svc.List(e.ctx, "T-1")
			require.NoError(t, err)
			assert.Equal(t, 1, list[0].Protection.Exposed)
			// 改掉、删掉密钥都不会让「曾经公开过」消失
			_, err = e.vault.Delete(e.ctx, "API_KEY")
			require.NoError(t, err)
			require.NoError(t, e.svc.Sweep(e.ctx))
			list, err = e.svc.List(e.ctx, "T-1")
			require.NoError(t, err)
			assert.Equal(t, 1, list[0].Protection.Exposed)
			assert.Len(t, e.notices, 1)
		})
	}
}

// 建分享之后才写出、从一开始就遮住的密钥：通知一次「已遮住」，不算公开过；之后再有命中不再通知。
func TestLaterHitsNotifyOnce(t *testing.T) {
	e := newEnv(t)
	e.put("API_KEY", keyA)
	_, err := e.st.DB.Exec(`UPDATE secrets SET updated_at = 1`)
	require.NoError(t, err)
	e.thread("T-1", "标题", nil)
	e.say("T-1", "e1", "", "user", "开始", shareTime)
	sh := e.share("T-1", apigen.ShareModeLive, false)
	require.NoError(t, e.svc.Sweep(e.ctx))
	require.Empty(t, e.notices)
	e.say("T-1", "e2", "e1", "toolResult", keyA+" "+keyA, shareTime.Add(time.Minute))
	require.NoError(t, e.svc.Sweep(e.ctx))
	e.say("T-1", "e3", "e2", "toolResult", keyA, shareTime.Add(2*time.Minute))
	require.NoError(t, e.svc.Sweep(e.ctx))
	require.Len(t, e.notices, 1)
	assert.False(t, e.notices[0].Exposed)
	list, err := e.svc.List(e.ctx, "T-1")
	require.NoError(t, err)
	assert.Equal(t, 3, list[0].Protection.Masked)
	assert.Zero(t, list[0].Protection.Exposed)
	rep, err := e.svc.Protection(e.ctx, sh.ID)
	require.NoError(t, err)
	require.Len(t, rep.Items, 2)
	assert.Equal(t, "API_KEY", *rep.Items[0].SecretName)
	assert.Equal(t, "e2", rep.Items[0].EntryID)
	assert.Equal(t, 2, rep.Items[0].Count)
}

// 主人创建时确认过的值照旧公开（换掉之后也一样）；没有列给他看的其他密钥仍然遮住。
func TestAcknowledgedValuesStayPublic(t *testing.T) {
	const token = "ghp_A1b2C3d4E5f6A1b2C3d4E5f6A1b2C3d4E5f6"
	e := newEnv(t)
	e.thread("T-1", "标题", nil)
	e.say("T-1", "e1", "", "user", "公开的 "+token, shareTime)
	sh := e.share("T-1", apigen.ShareModeLive, true)
	require.Equal(t, 1, sh.Findings)
	e.put("API_KEY", keyA)
	e.say("T-1", "e2", "e1", "user", "又是 "+token+" 和 "+keyA, shareTime.Add(time.Minute))
	got := e.public(sh.Slug)
	assert.Contains(t, got, "又是 "+token+" 和 [REDACTED:credential]")
}

// reopen 以同一个数据库重建分享服务（相当于重启控制面），扫描也改用真实的密钥库。
func (e *env) reopen() {
	e.svc = share.New(share.Config{PublicURL: "https://oryn.example.com/", Now: func() time.Time { return e.now }, RoleKeySecret: []byte("server-key"), Box: e.box,
		Notify: func(_ context.Context, n share.Notice) error { e.notices = append(e.notices, n); return nil }}, e.st, e.th, e.hub, e.att, e.orbs, e.vault)
}

// 有一条密钥读不出来：匿名端 503，主人看得到原因；修好之后内容自动恢复，一条不少。
func TestPausedWhileSecretsUnreadable(t *testing.T) {
	e := newEnv(t)
	e.put("API_KEY", keyA)
	e.thread("T-1", "标题", nil)
	e.say("T-1", "e1", "", "user", "值 "+keyB, shareTime)
	sh := e.share("T-1", apigen.ShareModeLive, false)
	_, err := e.st.DB.Exec(`UPDATE secrets SET value_enc = x'00'`)
	require.NoError(t, err)
	e.reopen()
	_, err = e.svc.PublicEntries(e.ctx, sh.Slug, 0, 0)
	var se *share.Error
	require.ErrorAs(t, err, &se)
	assert.Equal(t, http.StatusServiceUnavailable, se.Status)
	assert.Equal(t, "share_paused", se.Code)
	assert.NotContains(t, se.Message, "API_KEY")
	for _, p := range []string{"/s/" + sh.Slug + ".md"} {
		rec := httptest.NewRecorder()
		e.svc.PageHandler(http.NotFoundHandler()).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, p, nil))
		assert.Equal(t, http.StatusServiceUnavailable, rec.Code)
	}
	list, err := e.svc.List(e.ctx, "T-1")
	require.NoError(t, err)
	require.NotNil(t, list[0].Protection.Paused)
	assert.Contains(t, list[0].Protection.Paused.Reason, "API_KEY")

	e.put("API_KEY", keyB)
	time.Sleep(1100 * time.Millisecond) // 失败结果沿用一秒
	assert.Contains(t, e.public(sh.Slug), "值 [REDACTED:credential]")
	list, err = e.svc.List(e.ctx, "T-1")
	require.NoError(t, err)
	assert.Nil(t, list[0].Protection.Paused)
}

// 旧密文暂存后控制面在换成指纹之前重启：启动后接着处理；解不开的直接删掉并计入「认不出」，不无限期留着。服务器密钥换掉后
// 旧指纹失效，同样计入。
func TestRetiredValuesAfterCrash(t *testing.T) {
	e := newEnv(t)
	e.put("API_KEY", keyA)
	e.put("OTHER", keyB)
	e.thread("T-1", "标题", nil)
	e.say("T-1", "e1", "", "user", "值 "+keyA+" 完", shareTime)
	sh := e.share("T-1", apigen.ShareModeLive, false)
	for _, n := range []string{"API_KEY", "OTHER"} {
		_, err := e.vault.Delete(e.ctx, n)
		require.NoError(t, err)
	}
	_, err := e.st.DB.Exec(`UPDATE retired_secret_values SET value_enc = x'00' WHERE aad = 'OTHER'`)
	require.NoError(t, err)
	e.reopen()
	assert.NotContains(t, e.public(sh.Slug), keyA)
	require.NoError(t, e.svc.Sweep(e.ctx))
	var left int
	require.NoError(t, e.st.DB.QueryRow(`SELECT COUNT(*) FROM retired_secret_values`).Scan(&left))
	assert.Zero(t, left)
	assert.NotContains(t, e.public(sh.Slug), keyA)
	list, err := e.svc.List(e.ctx, "T-1")
	require.NoError(t, err)
	assert.Equal(t, 1, list[0].Protection.LostKeys)

	e.svc = share.New(share.Config{RoleKeySecret: []byte("other-key"), Box: e.box}, e.st, e.th, e.hub, e.att, e.orbs, fakeSecrets{})
	list, err = e.svc.List(e.ctx, "T-1")
	require.NoError(t, err)
	assert.Equal(t, 2, list[0].Protection.LostKeys)
}

// 主人把条目改成不保密而值没变：不再当作密钥。短值从不参与，正常内容不受影响。
func TestPlainAndShortValuesNotMasked(t *testing.T) {
	e := newEnv(t)
	_, err := e.st.DB.Exec(`INSERT INTO projects (id, name, created_at, updated_at) VALUES ('prj_1', 'p', 1, 1)`)
	require.NoError(t, err)
	for _, secret := range []bool{true, false} {
		_, err = e.vault.PutProject(e.ctx, "prj_1", "REGION", "env", "cn-north-1a", secret)
		require.NoError(t, err)
	}
	e.put("DEBUG", "true")
	e.put("PORT", "8080")
	e.thread("T-1", "标题", nil)
	e.say("T-1", "e1", "", "user", "true 8080 cn-north-1a", shareTime)
	sh := e.share("T-1", apigen.ShareModeLive, false)
	assert.Contains(t, e.public(sh.Slug), "true 8080 cn-north-1a")
	require.NoError(t, e.svc.Sweep(e.ctx))
	assert.Contains(t, e.public(sh.Slug), "true 8080 cn-north-1a")
}

// 访问只记次数与时间；翻页与续传不重复计。
func TestShareOpensCounted(t *testing.T) {
	e := newEnv(t)
	e.thread("T-1", "标题", nil)
	e.say("T-1", "e1", "", "user", "a", shareTime)
	sh := e.share("T-1", apigen.ShareModeLive, false)
	for _, after := range []int64{0, 1, 0} {
		p, err := e.svc.PublicEntries(e.ctx, sh.Slug, after, 0)
		require.NoError(t, err)
		p.Release()
	}
	for range 2 {
		list, err := e.svc.List(e.ctx, "T-1")
		require.NoError(t, err)
		assert.Equal(t, 2, list[0].Protection.Opens)
		require.NotNil(t, list[0].Protection.LastOpenAt)
		require.NoError(t, e.svc.Sweep(e.ctx)) // 落库之后数字不变
	}
}

// 引用到的 SVG 里有密钥：整个不公开；没有的照常。
func TestTextBlobWithSecretWithheld(t *testing.T) {
	e := newEnv(t)
	e.put("API_KEY", keyA)
	e.thread("T-1", "标题", nil)
	bad, good := strings.Repeat("a", 64), strings.Repeat("b", 64)
	for sha, body := range map[string]string{bad: "<svg>" + keyA + "</svg>", good: "<svg>ok</svg>"} {
		p := filepath.Join(e.dir, sha)
		require.NoError(t, os.WriteFile(p, []byte(body), 0o600))
		e.th.blobs[sha] = p
	}
	e.say("T-1", "e1", "", "user", "blob:sha256:"+bad+" blob:sha256:"+good, shareTime)
	sh := e.share("T-1", apigen.ShareModeLive, false)
	_, _, err := e.svc.PublicBlob(e.ctx, sh.Slug, bad)
	require.ErrorIs(t, err, share.ErrNotFound)
	_, f, err := e.svc.PublicBlob(e.ctx, sh.Slug, good)
	require.NoError(t, err)
	_ = f.Close()
}
