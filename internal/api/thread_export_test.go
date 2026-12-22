package api_test

import (
	"encoding/json"
	"mime"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/api"
	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/auth"
	"github.com/Lynricsy/Oryn/internal/share"
	"github.com/Lynricsy/Oryn/internal/store"
	"github.com/Lynricsy/Oryn/internal/store/db"
	"github.com/Lynricsy/Oryn/internal/threads"
	"github.com/Lynricsy/Oryn/internal/transcript"
)

func TestThreadExport(t *testing.T) {
	ctx := t.Context()
	st, err := store.Open(ctx, t.TempDir())
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	_, token, err := auth.CreateDevice(ctx, st, "export", "cli", "")
	require.NoError(t, err)
	s := &api.Server{Deps: api.Deps{Store: st, AuthMiddleware: auth.Middleware(st)}}
	s.Shares = &api.ShareDeps{Service: share.New(share.Config{}, st, shareBlobThreads{}, nopShareHub{}, nil, nil, nil)}
	h := api.NewRouter(s)
	const tid = gateThreadID
	const restricted = "T-01932f6e-8d1a-7c3b-9f2e-0123456789ac"
	for id, kind := range map[string]string{tid: threads.KindWork, restricted: threads.KindAssistant} {
		require.NoError(t, st.Q.CreateThread(ctx, db.CreateThreadParams{ID: id, Kind: kind, Title: "测试导出", TitleSource: "user", State: "idle", SessionDir: id, CreatedAt: 1, UpdatedAt: 1}))
	}
	get := func(id, query string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodGet, "/api/v1/threads/"+id+"/export?"+query, nil)
		r.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	put := func(id, parent, kind, fields string) {
		t.Helper()
		p := db.UpsertEntryParams{ThreadID: tid, File: "s.jsonl", EntryID: id, Type: kind,
			Payload: []byte(`{"id":"` + id + `","type":"` + kind + `",` + fields + `}`)}
		if parent != "" {
			p.ParentID = &parent
		}
		_, err := st.Q.UpsertEntry(ctx, p)
		require.NoError(t, err)
	}
	marker := "sk-" + strings.Repeat("X", 24)
	put("u1", "", "message", `"message":{"role":"user","content":"第一问"}`)
	put("a1", "u1", "message", `"message":{"role":"assistant","content":[{"type":"text","text":"**第一答** ![外图](https://example.org/p.png)\n\n<script>alert(1)</script>"}]}`)
	put("old", "a1", "message", `"message":{"role":"user","content":"旧分支 `+marker+`"}`)
	put("u2", "a1", "message", `"message":{"role":"user","content":"第二问"}`)
	put("a2", "u2", "message", `"message":{"role":"assistant","content":[{"type":"thinking","thinking":"仅原始条目"},{"type":"toolCall","name":"lookup","id":"c1","arguments":{"nested":{"value":"参数值"}}}]}`)
	put("r2", "a2", "message", `"message":{"role":"toolResult","toolCallId":"c1","toolName":"lookup","content":[{"type":"text","text":"结果正文"}],"details":{"nested":[{"value":"`+marker+`"}]}}`)
	require.NoError(t, st.Q.SetThreadLeaf(ctx, db.SetThreadLeafParams{ID: tid, LeafEntryID: new("r2")}))
	for format, media := range map[string]string{"md": "text/markdown", "json": "application/json", "html": "text/html"} {
		t.Run(format, func(t *testing.T) {
			q := "format=" + format
			blocked := get(tid, q)
			require.Equal(t, 409, blocked.Code)
			assert.Empty(t, blocked.Header().Get("Content-Disposition"))
			assert.NotContains(t, blocked.Body.String(), marker)
			var c apigen.ThreadExportConflict
			require.NoError(t, json.Unmarshal(blocked.Body.Bytes(), &c))
			assert.Equal(t, apigen.ShareScanConflictCodeSecretsFound, c.Code)
			require.Len(t, c.Scan.Findings, 1)
			assert.Equal(t, "r2", c.Scan.Findings[0].EntryID)
			clean := get(tid, q+"&untilSeq=3&mode=snapshot")
			require.Equal(t, 200, clean.Code, clean.Body.String())
			assert.Contains(t, clean.Body.String(), "第一问")
			assert.NotContains(t, clean.Body.String(), "旧分支")
			assert.NotContains(t, clean.Body.String(), "第二问")
			require.Equal(t, int64(6), c.UntilSeq)
			require.NotEmpty(t, c.ScanToken)
			assert.Equal(t, 409, get(tid, q+"&acknowledgeFindings=true").Code)
			w := get(tid, q+"&acknowledgeFindings=true&ackToken="+c.ScanToken)
			require.Equal(t, 200, w.Code)
			assert.Equal(t, media, strings.Split(w.Header().Get("Content-Type"), ";")[0])
			disp, params, err := mime.ParseMediaType(w.Header().Get("Content-Disposition"))
			require.NoError(t, err)
			assert.Equal(t, "attachment", disp)
			assert.Equal(t, tid+"."+format, params["filename"])
			body := w.Body.String()
			for _, text := range []string{"第一问", "第一答", "lookup", "参数值", "结果正文"} {
				assert.Contains(t, body, text)
			}
			assert.NotContains(t, body, "旧分支")
			if format == "json" {
				var entries []transcript.Entry
				require.NoError(t, json.Unmarshal(w.Body.Bytes(), &entries))
				require.Len(t, entries, 5)
				assert.Contains(t, string(entries[4].Payload), marker)
				assert.Contains(t, body, "仅原始条目")
			} else {
				assert.NotContains(t, body, "仅原始条目")
				assert.Contains(t, body, "<details>")
				assert.Contains(t, body, "</details>")
			}
			if format == "html" {
				assert.Contains(t, body, "<strong>第一答</strong>")
				assert.NotContains(t, body, "<script>")
				assert.NotContains(t, body, "<img")
				assert.NotContains(t, body, "https://example.org/")
			}
		})
	}
	assert.Equal(t, 404, get(restricted, "format=json&acknowledgeFindings=true").Code)
	assert.Equal(t, 400, get(tid, "format=pdf").Code)
	assert.Equal(t, 400, get(tid, "format=md&after=-1").Code)
	put("raw", "r2", "custom", `"data":{"nested":[{"key":"\u0073`+marker[1:]+`"}]}`)
	put("args", "raw", "message", `"message":{"role":"assistant","content":[{"type":"toolCall","name":"run","id":"c2","arguments":{"nested":{"x":"`+marker+`"}}}]}`)
	// Markdown 实体解码后才形成连续命中，不能只扫渲染前的 payload。
	put("html", "args", "message", `"message":{"role":"user","content":"sk&#45;`+strings.Repeat("Y", 24)+`"}`)
	require.NoError(t, st.Q.SetThreadLeaf(ctx, db.SetThreadLeafParams{ID: tid, LeafEntryID: new("html")}))
	assert.Equal(t, 409, get(tid, "format=json&after=6&untilSeq=7").Code)
	assert.Equal(t, 409, get(tid, "format=md&after=7&untilSeq=8").Code)
	assert.Equal(t, 409, get(tid, "format=html&after=8").Code)
	assert.Equal(t, 200, get(tid, "format=md&after=8").Code)

	// 即使确认时给了旧上界，换叶子也要重新确认；同一叶子原地改写则只有内容摘要能发现。
	conflict := func(query string) apigen.ThreadExportConflict {
		t.Helper()
		w := get(tid, query)
		require.Equal(t, 409, w.Code)
		var c apigen.ThreadExportConflict
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &c))
		require.NotEmpty(t, c.ScanToken)
		return c
	}
	const confirm = "format=md&acknowledgeFindings=true&ackToken="
	initial := conflict("format=md")
	assert.Equal(t, 200, get(tid, confirm+initial.ScanToken).Code)
	conflict("format=json&acknowledgeFindings=true&ackToken=" + initial.ScanToken)
	conflict(confirm + initial.ScanToken + "&after=1")
	put("new", "html", "message", `"message":{"role":"user","content":"`+marker+`"}`)
	require.NoError(t, st.Q.SetThreadLeaf(ctx, db.SetThreadLeafParams{ID: tid, LeafEntryID: new("new")}))
	added := conflict(confirm + initial.ScanToken)
	assert.Equal(t, int64(10), added.UntilSeq)
	assert.NotEqual(t, initial.ScanToken, added.ScanToken)
	assert.Equal(t, 200, get(tid, confirm+added.ScanToken).Code)
	// 只改工具结果里不出现在 Markdown 节选中的字段，扫描预览和文件本身都不变。
	put("r2", "a2", "message", `"message":{"role":"toolResult","toolCallId":"c1","toolName":"lookup","content":[{"type":"text","text":"结果正文"}],"details":{"nested":[{"value":"sk-X`+strings.Repeat("Z", 21)+`XX"}]}}`)
	rewritten := conflict(confirm + added.ScanToken)
	assert.NotEqual(t, added.ScanToken, rewritten.ScanToken)
	limited := conflict("format=md&untilSeq=6")
	require.NoError(t, st.Q.SetThreadLeaf(ctx, db.SetThreadLeafParams{ID: tid, LeafEntryID: new("html")}))
	switched := conflict(confirm + limited.ScanToken + "&untilSeq=6")
	assert.NotEqual(t, limited.ScanToken, switched.ScanToken)
	assert.Equal(t, 200, get(tid, confirm+switched.ScanToken+"&untilSeq=6").Code)
	require.NoError(t, st.Q.SetThreadLeaf(ctx, db.SetThreadLeafParams{ID: tid, LeafEntryID: new("a1")}))
	clean := conflict(confirm + switched.ScanToken + "&untilSeq=6")
	assert.Empty(t, clean.Scan.Findings)
}
