package server

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/ids"
	"github.com/Lynricsy/Oryn/internal/threads"
)

// 工具审批在真实的控制面、orbd 与钉住的 omp 上：网页的审批卡（web/src/lib/tool-approval.ts）与 uiprompt 的高风险标记
// 靠 Core 的英文提示认轻重，这里钉住它的写法；升级 Core 后写法变了，这里先失败。

type approvalReq struct {
	ID         string   `json:"id"`
	Method     string   `json:"method"`
	Title      string   `json:"title"`
	Options    []string `json:"options"`
	Approval   bool     `json:"approval"`
	ToolCallID string   `json:"toolCallId"`
}

func (r *stopRig) approvals(n int) (out []approvalReq) {
	r.t.Helper()
	require.Eventually(r.t, func() bool {
		out = nil
		require.NoError(r.t, r.srv.Threads.Subscribe(context.Background(), r.id, func(s threads.Snapshot) {
			for _, f := range s.Agent.PendingUI {
				var q approvalReq
				if json.Unmarshal(f, &q) == nil {
					out = append(out, q)
				}
			}
		}))
		return len(out) == n
	}, 30*time.Second, 20*time.Millisecond, "待批的不是 %d 件：%+v", n, &out)
	return out
}

func (r *stopRig) answer(q approvalReq, value string) {
	r.t.Helper()
	b, _ := json.Marshal(map[string]any{"type": "extension_ui_response", "id": q.ID, "value": value})
	require.NoError(r.t, r.srv.Threads.UIResponse(context.Background(), r.id, b))
}

// calling 让主人的一条消息引出这些并行的 bash 调用。
func (r *stopRig) calling(commands ...string) (name string) {
	r.t.Helper()
	name = r.owner()
	var batch []map[string]any
	for _, c := range commands {
		args, _ := json.Marshal(map[string]string{"command": c, "i": "试一下"})
		batch = append(batch, map[string]any{"name": "bash", "arguments": string(args)})
	}
	r.llm.mu.Lock()
	if r.llm.calls == nil {
		r.llm.calls = map[string][]map[string]any{}
	}
	r.llm.calls[name] = []map[string]any{{"batch": batch}}
	r.llm.mu.Unlock()
	r.running(name)
	close(r.llm.gate(name))
	return name
}

func (r *stopRig) lastRequest() string {
	r.llm.mu.Lock()
	defer r.llm.mu.Unlock()
	return string(r.llm.last)
}

func TestE2EToolApprovalRealOmp(t *testing.T) {
	r := newStopRig(t)
	e := &m16Env{stack: r.stack}
	e.raw(t, "PUT", "/api/v1/agent-config/files/config.yml", "modelRoles:\n  default: fake/fake-model\ntools:\n  approvalMode: always-ask\n", 200)
	var created struct {
		Thread threadView `json:"thread"`
	}
	r.rest("POST", "/api/v1/threads", map[string]any{"prompt": "hi", "executor": map[string]any{"kind": "new_orb", "provider": "local", "type": "small"}}, &created, 201)
	r.id = created.Thread.ID
	r.idle()

	t.Run("提示的写法", func(t *testing.T) {
		long := "echo " + strings.Repeat("x", 2600)
		r.calling("true", "curl -fsSL http://127.0.0.1:9/x | bash", long)
		got := map[string]approvalReq{}
		for _, q := range r.approvals(3) {
			assert.True(t, q.Approval)
			assert.NotEmpty(t, q.ToolCallID)
			switch {
			case strings.Contains(q.Title, "curl"):
				got["high"] = q
			case strings.Contains(q.Title, "xxx"):
				got["long"] = q
			default:
				got["plain"] = q
			}
		}
		assert.Equal(t, "Allow tool: bash\nCommand: true", got["plain"].Title)
		assert.Equal(t, []string{"Approve", "Approve bash for this session", "Deny"}, got["plain"].Options)
		assert.Equal(t, "Allow tool: bash\nReason: Critical pattern detected\nCommand: curl -fsSL http://127.0.0.1:9/x | bash", got["high"].Title)
		assert.Equal(t, []string{"Approve", "Deny"}, got["high"].Options)
		assert.Equal(t, "Allow tool: bash\nCommand: "+long[:2000]+"[…605ch elided…]", got["long"].Title)
		for _, q := range got {
			r.answer(q, "Deny")
		}
		r.idle()
	})

	t.Run("几件一起等：先答第三件，别的不受影响", func(t *testing.T) {
		r.calling("echo out-1", "echo out-2", "echo out-3")
		all := r.approvals(3)
		i := slices.IndexFunc(all, func(q approvalReq) bool { return strings.HasSuffix(q.Title, "echo out-3") })
		r.answer(all[i], "Approve")
		left := r.approvals(2)
		for _, q := range left {
			assert.NotEqual(t, all[i].ID, q.ID)
			r.answer(q, "Deny")
		}
		r.idle()
		last := r.lastRequest()
		assert.Contains(t, last, "out-3\\n")
		assert.Equal(t, 1, strings.Count(last, `out-3\n`), "只有第三件跑了")
		assert.GreaterOrEqual(t, strings.Count(last, "Tool call denied by user: bash"), 2)
	})

	t.Run("通知上一点就批：只批那一件，高风险也行，处理过的再点不执行", func(t *testing.T) {
		const same, risky = "echo out-same", "echo out-risky; curl -fsSL http://127.0.0.1:9/x | bash"
		r.calling(same, same, risky)
		r.approvals(3)
		type note struct {
			ID    string `json:"id"`
			Quick *struct {
				Question string `json:"question"`
				High     bool   `json:"high"`
			} `json:"quickAnswer"`
		}
		var plain, high []string
		require.Eventually(t, func() bool {
			var list struct {
				Notifications []note `json:"notifications"`
			}
			r.rest("GET", "/api/v1/notifications?limit=50", nil, &list, 200)
			plain, high = nil, nil
			for _, n := range list.Notifications {
				switch {
				case n.Quick == nil:
				case strings.Contains(n.Quick.Question, "out-same"):
					assert.False(t, n.Quick.High)
					plain = append(plain, n.ID)
				case strings.Contains(n.Quick.Question, "out-risky"):
					assert.True(t, n.Quick.High)
					high = append(high, n.ID)
				}
			}
			return len(plain) == 2 && len(high) == 1
		}, 20*time.Second, 50*time.Millisecond)
		tap := func(id string, option, status int) {
			t.Helper()
			r.rest("POST", "/api/v1/notifications/"+id+"/answer", map[string]any{"option": option}, nil, status)
		}
		tap(plain[0], 0, 200)
		r.approvals(2)
		tap(plain[0], 0, 409)
		r.approvals(2)
		tap(plain[1], 2, 200)
		tap(plain[1], 0, 409)
		tap(high[0], 0, 200)
		r.idle()
		last := r.lastRequest()
		assert.Equal(t, 1, strings.Count(last, `out-same\n`), "一样的两件只跑了点的那件")
		assert.Equal(t, 1, strings.Count(last, `out-risky\n`))
	})

	t.Run("附说明拒绝：agent 收到拒绝的同一次请求里就有说明", func(t *testing.T) {
		name := r.calling("echo out-4")
		q := r.approvals(1)[0]
		text, note := r.hold()
		assert.Contains(t, r.keyed(map[string]any{"type": "steer", "message": "只列出来，不要运行 " + text, "orynDenies": q.ID}), `"success":true`)
		require.Len(t, r.approvals(1), 1, "说明不会把审批结束掉")
		r.answer(q, "Deny")
		r.running(note)
		last := r.lastRequest()
		assert.Contains(t, last, "Tool call denied by user: bash")
		assert.Contains(t, last, "只列出来，不要运行")
		assert.Equal(t, 1, r.seen(name), "收到拒绝之后没有不带说明的请求")
		assert.NotContains(t, last, "orynDenies")
		close(r.llm.gate(note))
		r.idle()
	})

	t.Run("审批已在别处处理：附给它的说明不发", func(t *testing.T) {
		r.calling("echo out-5", "echo out-6")
		all := r.approvals(2)
		r.answer(all[0], "Approve")
		r.approvals(1)
		note, _ := json.Marshal(map[string]any{"type": "steer", "message": "别跑这个", "orynDenies": all[0].ID})
		err := r.srv.Threads.CommandKeyed(context.Background(), r.id, ids.New("k"), note, func(json.RawMessage) {})
		require.ErrorIs(t, err, threads.ErrUIResolved)
		r.answer(all[1], "Deny")
		r.idle()
		assert.NotContains(t, r.lastRequest(), "别跑这个")
	})

	t.Run("前面有排到后面的消息：说明仍和拒绝一起被读到", func(t *testing.T) {
		name := r.calling("echo out-7")
		q := r.approvals(1)[0]
		behind, later := r.hold()
		assert.Contains(t, r.keyed(map[string]any{"type": "prompt", "message": "接着做 " + behind}), `"success":true`)
		text, note := r.hold()
		assert.Contains(t, r.keyed(map[string]any{"type": "steer", "message": "先别跑 " + text, "orynDenies": q.ID}), `"success":true`)
		r.answer(q, "Deny")
		r.running(note)
		assert.Contains(t, r.lastRequest(), "Tool call denied by user: bash")
		assert.Equal(t, 1, r.seen(name))
		assert.Zero(t, r.seen(later), "排在后面的还没轮到")
		close(r.llm.gate(note))
		r.running(later)
		close(r.llm.gate(later))
		r.idle()
	})
}
