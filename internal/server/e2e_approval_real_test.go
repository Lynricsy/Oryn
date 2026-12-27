package server

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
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

// tap 是网页审批卡的一次点击：经一条 WS 连接、带幂等键作答。
func (w *rawWS) tap(thread, id, key, req, value string) {
	w.t.Helper()
	w.send(map[string]any{"type": "ui.response", "id": id, "key": key, "threadId": thread,
		"frame": map[string]any{"type": "extension_ui_response", "id": req, "value": value}})
}

// reply 等客户端 id 为 id 的那次作答的回执，受理了返回空串，否则返回错误码。
func (w *rawWS) reply(id string) string {
	w.t.Helper()
	deadline := time.After(60 * time.Second)
	for {
		select {
		case b, ok := <-w.ch:
			require.True(w.t, ok, "WS 连接被关闭")
			var m struct{ Type, ID, Code string }
			if json.Unmarshal(b, &m) != nil || m.ID != id {
				continue
			}
			switch m.Type {
			case "res":
				return ""
			case "error":
				return m.Code
			}
		case <-deadline:
			w.t.Fatal("没有等到作答的回执：" + id)
		}
	}
}

// noteOf 等问题里含 text 的那条待批通知，返回它的 id。
func (r *stopRig) noteOf(text string) string {
	r.t.Helper()
	return r.waitNotification(20*time.Second, func(n apigen.Notification) bool {
		return n.QuickAnswer != nil && strings.Contains(n.QuickAnswer.Question, text)
	}).ID
}

// tapNote 在通知（收件箱、系统通知同一个接口）上批准，返回错误码；受理了为空串。
func (r *stopRig) tapNote(id string) string {
	req, _ := http.NewRequest("POST", r.http.URL+"/api/v1/notifications/"+id+"/answer", strings.NewReader(`{"option":0}`))
	req.Header.Set("Authorization", "Bearer "+r.token)
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err.Error()
	}
	defer resp.Body.Close()
	var e struct{ Code string }
	_ = json.NewDecoder(resp.Body).Decode(&e)
	if resp.StatusCode != http.StatusOK && e.Code == "" {
		return resp.Status
	}
	return e.Code
}

// approvalRig 起一条每次都要审批的真实线程。
func approvalRig(t *testing.T) *stopRig {
	r := newStopRig(t)
	(&m16Env{stack: r.stack}).raw(t, "PUT", "/api/v1/agent-config/files/config.yml", "modelRoles:\n  default: fake/fake-model\ntools:\n  approvalMode: always-ask\n", 200)
	var created struct {
		Thread threadView `json:"thread"`
	}
	r.rest("POST", "/api/v1/threads", map[string]any{"prompt": "hi", "executor": map[string]any{"kind": "new_orb", "provider": "local", "type": "small"}}, &created, 201)
	r.id = created.Thread.ID
	r.idle()
	return r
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
	r := approvalRig(t)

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

// 已经结束的审批再批准：不执行，并说明是过期。命令往文件里追加一行，数行数就是跑了几次。
func TestE2EToolApprovalExpiredRealOmp(t *testing.T) {
	useM19Notify(t)
	r := approvalRig(t)
	out := filepath.Join(t.TempDir(), "ran")
	// 审批以 end 的方式结束后，从对话、收件箱（与系统通知同一个接口）各批一次
	late := func(t *testing.T, end func()) {
		mark := "expired-" + ids.New("m")
		r.calling("echo " + mark + " >> " + out)
		q := r.approvals(1)[0]
		note := r.noteOf(mark)
		end()
		require.Eventually(t, func() bool { return r.srv.Threads.UIExpired(context.Background(), r.id, q.ID) }, 30*time.Second, 20*time.Millisecond)
		w := r.dialRaw()
		w.tap(r.id, "late", ids.New("k"), q.ID, "Approve")
		assert.Equal(t, "ui_expired", w.reply("late"), "对话里的卡")
		assert.Equal(t, "input_expired", r.tapNote(note), "收件箱与系统通知")
		assert.Equal(t, "input_expired", r.tapNote(note), "再点一次也一样")
	}
	t.Run("主人停了这一轮", func(t *testing.T) {
		late(t, func() {
			turn, err := r.srv.Threads.RunningTurn(context.Background(), r.id)
			require.NoError(t, err)
			require.NotNil(t, turn)
			b, _ := json.Marshal(map[string]string{"type": "abort", "orynTurn": turn.ID})
			require.NoError(t, r.srv.Threads.Command(context.Background(), r.id, b, func(json.RawMessage) {}))
		})
		r.idle()
		assert.NoFileExists(t, out)
	})
	t.Run("agent 进程没了", func(t *testing.T) {
		late(t, func() {
			orbd := orbdPID(r.waitThread(r.id, 10*time.Second, func(v threadView) bool { return v.OrbID != "" }).OrbID)
			require.NotZero(t, orbd)
			require.NoError(t, exec.Command("pkill", "-KILL", "-P", strconv.Itoa(orbd)).Run())
		})
		r.running("resume1") // 会自动续跑；没有人批准，命令仍不该执行
		close(r.llm.gate("resume1"))
		r.idle()
		assert.NoFileExists(t, out)
	})
}

// 同一件审批：批准后马上断线再重连、同一次批准送到两回、几台设备同时批，命令都只跑一次。
func TestE2EToolApprovalOnceRealOmp(t *testing.T) {
	useM19Notify(t)
	r := approvalRig(t)
	dir := t.TempDir()
	lines := func(t *testing.T, file string) int {
		b, err := os.ReadFile(file)
		require.NoError(t, err)
		return strings.Count(string(b), "\n")
	}
	// 开出一件审批，act 去批，等线程静止后数跑了几次
	round := func(t *testing.T, act func(q approvalReq, mark string)) {
		t.Helper()
		mark := ids.New("once")
		file := filepath.Join(dir, mark)
		r.calling("echo ran >> " + file)
		act(r.approvals(1)[0], mark)
		r.idle()
		assert.Equal(t, 1, lines(t, file), "跑了几次")
	}

	t.Run("批准后页面断线，重连后用同一个键重交", func(t *testing.T) {
		for range 3 {
			round(t, func(q approvalReq, _ string) {
				key := ids.New("k")
				a := r.dialRaw()
				a.tap(r.id, "a", key, q.ID, "Approve")
				_ = a.c.CloseNow()
				b := r.dialRaw()
				b.tap(r.id, "b", key, q.ID, "Approve")
				assert.Empty(t, b.reply("b"), "重交的那次也是受理")
			})
		}
	})

	t.Run("批准时控制面与环境断线再重连", func(t *testing.T) {
		row := r.threadRow(r.id)
		require.NotNil(t, row.OrbID)
		for i := range 4 {
			round(t, func(q approvalReq, _ string) {
				key := ids.New("k")
				w := r.dialRaw()
				if i%2 == 0 { // 断开之后才交
					r.srv.Orbs.Kick(*row.OrbID, "test")
				}
				w.tap(r.id, "a", key, q.ID, "Approve")
				if i%2 == 1 { // 交出去的同时断开
					r.srv.Orbs.Kick(*row.OrbID, "test")
				}
				first := w.reply("a")
				t.Logf("第 %d 次的回执：%q", i, first)
				w.tap(r.id, "b", key, q.ID, "Approve")
				w.reply("b")
				if first == "answer_undelivered" { // 明确没送到：主人再点一次
					w.tap(r.id, "c", ids.New("k"), q.ID, "Approve")
					w.reply("c")
				}
			})
		}
	})

	t.Run("同一次批准同时送到两回", func(t *testing.T) {
		for range 3 {
			round(t, func(q approvalReq, _ string) {
				key := ids.New("k")
				a, b := r.dialRaw(), r.dialRaw()
				a.tap(r.id, "a", key, q.ID, "Approve")
				b.tap(r.id, "b", key, q.ID, "Approve")
				assert.Empty(t, a.reply("a"))
				assert.Empty(t, b.reply("b"))
			})
		}
	})

	t.Run("两台设备与通知同时批", func(t *testing.T) {
		for range 5 {
			round(t, func(q approvalReq, mark string) {
				note := r.noteOf(mark)
				a, b := r.dialRaw(), r.dialRaw()
				tapped := make(chan string, 1)
				go func() { tapped <- r.tapNote(note) }()
				a.tap(r.id, "a", ids.New("k"), q.ID, "Approve")
				b.tap(r.id, "b", ids.New("k"), q.ID, "Approve")
				got := []string{a.reply("a"), b.reply("b"), <-tapped}
				// 答得一字不差的可以并成同一次、都算受理；其余的得知已在别处处理
				assert.Contains(t, got, "")
				for _, code := range got {
					assert.Contains(t, []string{"", "ui_resolved", "input_resolved"}, code)
				}
			})
		}
	})

	t.Run("一台批准、一台拒绝：先到的算数", func(t *testing.T) {
		for range 5 {
			file := filepath.Join(dir, ids.New("race"))
			r.calling("echo ran >> " + file)
			q := r.approvals(1)[0]
			a, b := r.dialRaw(), r.dialRaw()
			a.tap(r.id, "a", ids.New("k"), q.ID, "Approve")
			b.tap(r.id, "b", ids.New("k"), q.ID, "Deny")
			yes, no := a.reply("a"), b.reply("b")
			r.idle()
			if yes == "" {
				assert.Equal(t, "ui_resolved", no)
				assert.Equal(t, 1, lines(t, file))
			} else {
				assert.Equal(t, []string{"ui_resolved", ""}, []string{yes, no})
				assert.NoFileExists(t, file)
			}
		}
	})
}
