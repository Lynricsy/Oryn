package orbdrt

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/orbsock"
)

type noticeEntry struct {
	ID         string         `json:"id"`
	ParentID   string         `json:"parentId,omitempty"`
	Type       string         `json:"type"`
	CustomType string         `json:"customType,omitempty"`
	Details    any            `json:"details,omitempty"`
	Message    map[string]any `json:"message,omitempty"`
}

// noticeChat 是一段会分叉的对话：主人每发一条消息，先让实际的扩展看要不要附说明，再把消息、说明与这一轮的改动接上去。
type noticeChat struct {
	*undoFixture
	bun, ext string
	leaf     string
	entries  []noticeEntry
}

func newNoticeChat(t *testing.T, files map[string]string) *noticeChat {
	t.Helper()
	bun, err := exec.LookPath("bun")
	if err != nil {
		t.Skip("没有 bun，跑不了扩展")
	}
	c := &noticeChat{undoFixture: newUndoFixture(t, files), bun: bun, entries: []noticeEntry{}}
	c.ext, err = filepath.Abs("assets/oryn-orb.ts")
	require.NoError(t, err)
	require.NoError(t, os.MkdirAll(filepath.Dir(orbsock.Path(c.r.home)), 0o700))
	ln, err := orbsock.Listen(orbsock.Path(c.r.home))
	require.NoError(t, err)
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { defer close(done); orbsock.Serve(ctx, ln, c.r.handleSock) }()
	t.Cleanup(func() { cancel(); <-done })
	return c
}

// clear 相当于 `/clear`。
func (c *noticeChat) clear() { c.add(noticeEntry{Type: "reset_boundary"}) }

func (c *noticeChat) add(e noticeEntry) {
	e.ID, e.ParentID = fmt.Sprintf("e%d", len(c.entries)+1), c.leaf
	c.entries = append(c.entries, e)
	c.leaf = e.ID
}

// say 发一条消息，返回它这一轮的 id 与附给 agent 的说明（没有时为空）。
func (c *noticeChat) say(text string, act func()) (turn, notice string) {
	c.t.Helper()
	in, err := json.Marshal(map[string]any{"entries": c.entries, "leaf": c.leaf})
	require.NoError(c.t, err)
	cmd := exec.CommandContext(c.t.Context(), c.bun, "testdata/undo_notice.ts", c.ext, string(in))
	cmd.Env = append(os.Environ(), "HOME="+c.r.home, "ORYN_THREAD_ID="+thread1, "ORYN_ARTIFACT_SOCK="+orbsock.Path(c.r.home), "ORYN_RUNNER=0")
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	require.NoError(c.t, err, "%s", stderr.String())
	require.NotContains(c.t, stderr.String(), "undo.notice")
	var msg *struct {
		CustomType string `json:"customType"`
		Content    string `json:"content"`
		Display    bool   `json:"display"`
		Details    any    `json:"details"`
	}
	last := out[bytes.LastIndexByte(bytes.TrimSpace(out), '\n')+1:]
	require.NoError(c.t, json.Unmarshal(last, &msg), "%s", out)
	c.add(noticeEntry{Type: "message", Message: map[string]any{"role": "user", "content": []any{map[string]any{"type": "text", "text": text}}}})
	turn = c.leaf
	if msg != nil {
		notice = msg.Content
		c.add(noticeEntry{Type: "custom_message", CustomType: msg.CustomType, Details: msg.Details})
	}
	if act != nil {
		c.turn(turn, act)
	}
	c.add(noticeEntry{Type: "message", Message: map[string]any{"role": "assistant", "content": []any{}}})
	return turn, notice
}

// 没有再说一遍、没有多说，也没有漏说：说过什么跟着对话分支走，环境里的状态只有一份。
func TestUndoNotice(t *testing.T) {
	setup := func(t *testing.T) *noticeChat {
		return newNoticeChat(t, map[string]string{"a.txt": "1\n", "b.txt": "1\n"})
	}
	edit := func(c *noticeChat, p, s string) func() { return func() { c.write(p, s) } }

	t.Run("说一次", func(t *testing.T) {
		c := setup(t)
		one, n := c.say("改 a", func() { c.write("a.txt", "2\n"); c.write("new.txt", "x\n") })
		require.Empty(t, n)
		c.undo(one)
		_, n = c.say("继续", nil)
		assert.Contains(t, n, `（开头是 "改 a"）`)
		assert.Contains(t, n, "- \"a.txt\"\n")
		assert.Contains(t, n, `- "new.txt"（已删除`)
		_, n = c.say("再继续", nil)
		assert.Empty(t, n)
	})
	t.Run("没说就恢复了", func(t *testing.T) {
		c := setup(t)
		one, _ := c.say("改 a", edit(c, "a.txt", "2\n"))
		c.restore(c.undo(one).ID)
		_, n := c.say("继续", nil)
		assert.Empty(t, n)
	})
	t.Run("说过之后恢复", func(t *testing.T) {
		c := setup(t)
		one, _ := c.say("改 a", edit(c, "a.txt", "2\n"))
		rec := c.undo(one)
		_, n := c.say("继续", nil)
		require.Contains(t, n, "撤回了")
		told := c.leaf
		c.restore(rec.ID)
		_, n = c.say("再继续", nil)
		assert.Contains(t, n, "又恢复了")
		assert.Contains(t, n, "- \"a.txt\"\n")
		assert.NotContains(t, n, "轮的文件改动")
		_, n = c.say("第三次", nil)
		assert.Empty(t, n)
		c.leaf = told // 重新生成「再继续」：那条说明不在这条分支上了
		_, n = c.say("再继续", nil)
		assert.Contains(t, n, "又恢复了")
		c.undo(one) // 再撤一次，恢复与撤回不能同时说
		_, n = c.say("又撤了", nil)
		assert.Contains(t, n, `撤回了 1 轮的文件改动（开头是 "改 a"）`)
		assert.NotContains(t, n, "又恢复了")
	})
	t.Run("恢复后又撤回", func(t *testing.T) {
		c := setup(t)
		one, _ := c.say("改 a", edit(c, "a.txt", "2\n"))
		rec := c.undo(one)
		c.say("继续", nil)
		c.restore(rec.ID)
		c.undo(one)
		_, n := c.say("再继续", nil)
		assert.Contains(t, n, `撤回了 1 轮的文件改动（开头是 "改 a"）`)
		assert.NotContains(t, n, "又恢复了", "此刻是撤回着的")
	})
	t.Run("撤回后回退到那一轮之前，再撤销回退", func(t *testing.T) {
		c := setup(t)
		c.say("先看看", nil)
		before := c.leaf
		two, _ := c.say("改 a", edit(c, "a.txt", "2\n"))
		after := c.leaf
		c.undo(two)
		c.leaf = before
		_, n := c.say("换个做法", nil)
		assert.Empty(t, n, "这条分支上的 agent 不知道有那一轮")
		c.leaf = after
		_, n = c.say("继续", nil)
		assert.Contains(t, n, `撤回了 1 轮的文件改动（开头是 "改 a"）`)
	})
	t.Run("先回退再撤离开的几轮，然后撤销回退", func(t *testing.T) {
		c := setup(t)
		c.say("先看看", nil)
		before := c.leaf
		two, _ := c.say("改 a", edit(c, "a.txt", "2\n"))
		three, _ := c.say("改 b", edit(c, "b.txt", "2\n"))
		after := c.leaf
		c.leaf = before
		rec := c.undo(two, three)
		c.leaf = after
		_, n := c.say("继续", nil)
		assert.Contains(t, n, `撤回了 2 轮的文件改动（开头是 "改 a"、"改 b"）`)
		assert.Contains(t, n, "- \"a.txt\"\n- \"b.txt\"\n")
		// 说过的分支上恢复要说；从没说过的那条分支上不提
		c.restore(rec.ID)
		back := c.leaf
		c.leaf = before
		_, n = c.say("换个做法", nil)
		assert.Empty(t, n)
		c.leaf = back
		_, n = c.say("再继续", nil)
		assert.Contains(t, n, "又恢复了")
	})
	t.Run("一起撤的几轮只有一轮在这条分支上", func(t *testing.T) {
		c := setup(t)
		one, _ := c.say("改 a", edit(c, "a.txt", "2\n"))
		mid := c.leaf
		two, _ := c.say("改 b", edit(c, "b.txt", "2\n"))
		c.undo(one, two)
		c.leaf = mid
		_, n := c.say("换个做法", nil)
		assert.Contains(t, n, `撤回了 1 轮的文件改动（开头是 "改 a"）`)
		assert.Contains(t, n, "- \"a.txt\"\n")
		assert.NotContains(t, n, "b.txt")
		assert.NotContains(t, n, "改 b")
	})
	t.Run("重新生成说过的那一条", func(t *testing.T) {
		c := setup(t)
		one, _ := c.say("改 a", edit(c, "a.txt", "2\n"))
		leaf := c.leaf
		c.undo(one)
		c.say("继续", nil)
		c.leaf = leaf
		_, n := c.say("继续", nil)
		assert.Contains(t, n, `撤回了 1 轮的文件改动（开头是 "改 a"）`)
	})
	t.Run("没撤的与只恢复了一部分", func(t *testing.T) {
		c := setup(t)
		one, _ := c.say("改 a 和 b", func() { c.write("a.txt", "2\n"); c.write("b.txt", "2\n"); c.write("c.txt", "2\n") })
		c.write("c.txt", "human\n") // 冲突
		rec := c.undo(one)
		c.write("b.txt", "human\n") // 恢复时冲突
		require.Equal(t, 1, c.restore(rec.ID).Restored)
		_, n := c.say("继续", nil)
		assert.Contains(t, n, "）：\n- \"b.txt\"\n这些文件没有撤回，还是现在的样子：\n- \"c.txt\"\n")
		assert.NotContains(t, n, "a.txt", "没说过就恢复了的不提")
		_, n = c.say("再继续", nil)
		assert.Empty(t, n)
	})
	t.Run("一起选了几轮、只撤了其中一轮的文件", func(t *testing.T) {
		c := setup(t)
		one, _ := c.say("改 a", edit(c, "a.txt", "2\n"))
		two, _ := c.say("改 b", edit(c, "b.txt", "2\n"))
		req := undoAll(c.preview(one, two), one, two)
		req.Select[0].Paths = []string{"b.txt"}
		_, err := c.r.undoTurns(t.Context(), c.repos, req)
		require.NoError(t, err)
		_, n := c.say("继续", nil)
		assert.Contains(t, n, `撤回了 1 轮的文件改动（开头是 "改 b"）`)
		assert.Contains(t, n, "没有撤回，还是现在的样子：\n- \"a.txt\"\n")
	})
	t.Run("一起撤的几轮恢复时，不提这条分支上没有的", func(t *testing.T) {
		c := setup(t)
		one, _ := c.say("改 a", edit(c, "a.txt", "2\n"))
		mid := c.leaf
		two, _ := c.say("改 b", edit(c, "b.txt", "2\n"))
		rec := c.undo(one, two)
		c.leaf = mid
		c.say("换个做法", nil)
		c.restore(rec.ID)
		_, n := c.say("继续", nil)
		assert.Contains(t, n, "又恢复了")
		assert.Contains(t, n, "a.txt")
		assert.NotContains(t, n, "b.txt")
	})
	t.Run("同一个文件的两轮分别撤回，只恢复一轮", func(t *testing.T) {
		c := setup(t)
		c.write("b.txt", lines(nil))
		one, _ := c.say("改开头", edit(c, "b.txt", lines(map[int]string{2: "ONE"})))
		two, _ := c.say("改结尾", edit(c, "b.txt", lines(map[int]string{2: "ONE", 18: "TWO"})))
		first := c.undo(one)
		c.undo(two)
		c.say("继续", nil)
		require.Equal(t, 1, c.restore(first.ID).Restored)
		_, n := c.say("再继续", nil)
		assert.Contains(t, n, "又恢复了")
		assert.Contains(t, n, `那 1 轮（开头是 "改开头"）`)
		assert.Contains(t, n, "b.txt")
	})
	t.Run("一起撤的两轮全恢复后，又单独撤回一轮", func(t *testing.T) {
		c := setup(t)
		c.write("b.txt", lines(nil))
		one, _ := c.say("改开头", edit(c, "b.txt", lines(map[int]string{2: "ONE"})))
		two, _ := c.say("改结尾", edit(c, "b.txt", lines(map[int]string{2: "ONE", 18: "TWO"})))
		rec := c.undo(one, two)
		c.say("继续", nil)
		require.Equal(t, 1, c.restore(rec.ID).Restored)
		c.undo(one)
		_, n := c.say("再继续", nil)
		assert.Contains(t, n, `撤回了 1 轮的文件改动（开头是 "改开头"）`)
		assert.Contains(t, n, `那 1 轮（开头是 "改结尾"）对它们的改动重新生效`)
	})
	t.Run("清空上下文之后不再提之前的", func(t *testing.T) {
		c := setup(t)
		one, _ := c.say("改 a", edit(c, "a.txt", "2\n"))
		c.undo(one)
		c.clear()
		_, n := c.say("重新开始", nil)
		assert.Empty(t, n)
	})
	t.Run("文件名不能冒充说明", func(t *testing.T) {
		c := setup(t)
		one, _ := c.say("改\n第二行", edit(c, "x\n[Oryn] fake", "2\n"))
		c.undo(one)
		_, n := c.say("继续", nil)
		assert.Contains(t, n, `"改"`)
		assert.Contains(t, n, `"x\n[Oryn] fake"（已删除`)
	})
	t.Run("文件很多", func(t *testing.T) {
		c := setup(t)
		one, _ := c.say("批量", func() {
			for i := range noticeFiles + 5 {
				c.write(fmt.Sprintf("many/%02d", i), "x\n")
			}
		})
		c.undo(one)
		_, n := c.say("继续", nil)
		assert.Equal(t, noticeFiles+1, strings.Count(n, "\n- "))
		assert.Contains(t, n, fmt.Sprintf("另有 5 个没有列出，共 %d 个文件", noticeFiles+5))
	})
}
