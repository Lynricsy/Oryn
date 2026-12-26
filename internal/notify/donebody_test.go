package notify

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/store/db"
)

// say 依次写入一轮的条目：user、advisor、job 是一条没有正文可取的消息，其余是说完的答复。
func (f *fixture) say(threadID string, steps ...string) {
	f.t.Helper()
	var parent *string
	for i, step := range steps {
		id, typ := fmt.Sprintf("m%d", i), "message"
		var payload any
		switch step {
		case "user":
			payload = map[string]any{"message": map[string]any{"role": "user", "content": "修一下"}}
		case "advisor", "async-result":
			typ, payload = "custom_message", map[string]any{"customType": step, "content": "x"}
		default:
			payload = map[string]any{"message": map[string]any{"role": "assistant", "stopReason": "stop", "content": step}}
		}
		raw, err := json.Marshal(payload)
		require.NoError(f.t, err)
		_, err = f.st.Q.UpsertEntry(f.ctx, db.UpsertEntryParams{ThreadID: threadID, File: "s.jsonl", EntryID: id, ParentID: parent, Type: typ, Payload: raw})
		require.NoError(f.t, err)
		parent = &id
	}
}

// 完成通知先写结论，再注明顾问提醒后的补充；结论很长时两者都在，总长不超。
func TestDoneBodyKeepsConclusion(t *testing.T) {
	long := strings.Repeat("改了一处。", 200)
	for _, c := range []struct {
		name  string
		steps []string
		want  []string // 依次出现
	}{
		{"补了一句更正", []string{"user", "三个文件都改好了", "advisor", "是两个文件"}, []string{"三个文件都改好了", "补充：是两个文件"}},
		{"结论很长", []string{"user", "都改好了。" + long, "advisor", "是两个文件"}, []string{"都改好了。", "…", "补充：是两个文件"}},
		{"更正很长", []string{"user", "都改好了", "advisor", "是两个文件。" + long}, []string{"都改好了", "补充：是两个文件。"}},
		{"连着补充两次，第一次很长", []string{"user", "都改好了", "advisor", "是两个文件。" + long, "advisor", "更正：部署失败"}, []string{"都改好了", "是两个文件。", "补充：更正：部署失败"}},
		{"补充是一段代码", []string{"user", "都改好了", "advisor", "```\n<input disabled>\n```"}, []string{"都改好了", "<input disabled>"}},
		{"后台任务结束后又说一次", []string{"user", "改好了，等构建", "async-result", "构建通过"}, []string{"构建通过", "之前：改好了，等构建"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newFixture(t)
			id := f.thread("修复登录")
			f.say(id, c.steps...)
			f.done(id)
			ns := f.notifications()
			require.Len(t, ns, 1)
			body := ns[0].Body
			assert.LessOrEqual(t, len([]rune(body)), maxPushBody)
			for _, w := range c.want {
				i := strings.Index(body, w)
				require.GreaterOrEqual(t, i, 0, "%q 不在 %q 里", w, ns[0].Body)
				body = body[i+len(w):]
			}
		})
	}
}
