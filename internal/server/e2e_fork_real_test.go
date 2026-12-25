package server

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// 按默认方式（共用当前环境）分叉：新线程只有一份会话，历史与新消息各出现一次；原线程照常继续。
func TestE2EForkShareRealOmp(t *testing.T) {
	r := newResendRig(t)
	r.create()
	r.idle(r.id)
	source := r.id
	for _, name := range []string{"base", "left", "right"} {
		close(r.llm.gate(name))
	}
	prompt := func(key, text string) {
		t.Helper()
		_, ch := r.send("prompt", key, text)
		got := r.reply(ch)
		require.True(t, got.Success, "%s %s", got.Code, got.Error)
		require.Eventually(t, func() bool { return len(userTexts(t, r.stack, r.id, text)) > 0 }, 30*time.Second, 20*time.Millisecond)
		r.idle(r.id)
	}
	prompt("fork-base-key", "RUN-base")
	leaf := func() string {
		var out struct {
			Thread struct {
				LeafEntryID string `json:"leafEntryId"`
			} `json:"thread"`
		}
		r.rest("GET", "/api/v1/threads/"+r.id, nil, &out.Thread, 200)
		return out.Thread.LeafEntryID
	}()
	var out struct {
		Thread threadView `json:"thread"`
	}
	r.rest("POST", "/api/v1/threads/"+source+"/fork", map[string]any{"env": "share", "entryId": leaf}, &out, 201)
	r.id = out.Thread.ID
	r.idle(r.id)
	prompt("fork-right-key", "RUN-right")

	files, err := filepath.Glob(filepath.Join(r.drv.HomeDir(out.Thread.OrbID), ".oryn", "threads", r.id, "*.jsonl"))
	require.NoError(t, err)
	assert.Len(t, files, 1, "新线程没有另存一份会话")
	assert.Len(t, userTexts(t, r.stack, r.id, "RUN-base"), 1)
	assert.Len(t, userTexts(t, r.stack, r.id, "RUN-right"), 1)
	b, err := os.ReadFile(files[0])
	require.NoError(t, err)
	assert.NotContains(t, string(b), "open for writing")

	r.id = source
	prompt("fork-left-key", "RUN-left")
	assert.Len(t, userTexts(t, r.stack, source, "RUN-base"), 1)
	assert.Empty(t, userTexts(t, r.stack, source, "RUN-right"))
}
