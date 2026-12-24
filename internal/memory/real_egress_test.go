package memory_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/memory"
	"github.com/Lynricsy/Oryn/internal/secrets"
	"github.com/Lynricsy/Oryn/internal/store"
)

func newRealService(t *testing.T, r *realRig) *env {
	ctx := context.Background()
	st, err := store.Open(ctx, t.TempDir())
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	box, err := secrets.New(bytes.Repeat([]byte{7}, 32))
	require.NoError(t, err)
	e := &env{st: st, now: time.Now(), cfg: memory.Config{Active: true, Q: st.Q, Box: box, PublicURL: "http://" + r.addr, Gateway: r.llm, Secrets: newFakeKnown(),
		Family: func(context.Context, string, string) (apigen.MemoryFamily, error) {
			return apigen.MemoryFamilyOpenai, nil
		}}}
	e.svc = memory.New(e.cfg)
	return e
}

// oldRelay 是升级前的中转：不脱敏，也不看开关（对话请求只换模型名，嵌入与重排原样转给假下游）。
func (r *realRig) oldRelay(up string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		seg, native, _ := strings.Cut(strings.TrimPrefix(req.URL.Path, memory.RelayPathPrefix), "/")
		body, _ := io.ReadAll(req.Body)
		if seg == memory.RelayEmbed || seg == memory.RelayRerank {
			resp, err := http.Post(up+"/"+native, "application/json", bytes.NewReader(body))
			if err != nil {
				w.WriteHeader(http.StatusBadGateway)
				return
			}
			defer resp.Body.Close()
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(resp.StatusCode)
			_, _ = io.Copy(w, resp.Body)
			return
		}
		var m map[string]any
		_ = json.Unmarshal(body, &m)
		m["model"] = "oai/" + seg
		body, _ = json.Marshal(m)
		reply, err := r.llm(req.Context(), native, body)
		if err != nil {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		w.Header().Set("Content-Type", reply.ContentType)
		w.WriteHeader(reply.Status)
		_, _ = w.Write(reply.Body)
	})
}

// longPEM 是跨越多个切块的合成私钥（每行不同，都带 FAKE 开头）。
func longPEM() string {
	var b strings.Builder
	b.WriteString("-----BEGIN RSA PRIVATE KEY-----\n")
	for i := range 110 {
		fmt.Fprintf(&b, "FAKEpem%03d%s\n", i, strings.Repeat("aB3dE6gH9", 6))
	}
	b.WriteString("FAKEpemEnd==\n-----END RSA PRIVATE KEY-----")
	return b.String()
}

var realMarks = append([]string{"FAKEpem"}, fakeMarks...)

func (e *realEnv) model(id string) {
	e.rig.call(e.key, http.MethodPost, "/v1/default/banks/oryn/mental-models", map[string]any{"id": id, "name": "部署", "source_query": "部署",
		"tags": []string{"project:p"}, "trigger": map[string]any{"refresh_after_consolidation": true, "tags_match": "all_strict"}})
}

// quiet 核对 d 之内下游什么也没收到。
func (e *realEnv) quiet(t *testing.T, d time.Duration, what string) {
	t.Helper()
	time.Sleep(d)
	got := e.rig.take()
	assert.Empty(t, kinds(got), what)
}

// clean 等任务做完，核对下游收到了请求而且没有一处明文。
func (e *realEnv) clean(t *testing.T, what string) {
	t.Helper()
	e.rig.waitIdle(120 * time.Second)
	got := e.rig.take()
	t.Log(what, kinds(got))
	assert.NotEmpty(t, got, what)
	assert.Empty(t, leaked(got, realMarks...), what)
}

func TestRealUpgradeScrubsBacklogAndHolds(t *testing.T) {
	e := newRealEnv(t, "HINDSIGHT_API_WORKER_TASK_RETRY_BACKOFF_SECONDS=2", "HINDSIGHT_API_LLM_MAX_RETRIES=1",
		"HINDSIGHT_API_LLM_SEND_BANK_AS_USER=true", "HINDSIGHT_API_RERANKER_SEND_BANK_AS_HEADER=true")
	r := e.rig
	r.call(e.key, http.MethodPut, "/v1/default/banks/oryn", map[string]any{})

	// 升级前：没有脱敏地存下记忆、心智模型，再积压几条任务
	r.serve(r.oldRelay(r.up))
	e.oldRetain("oryn", "d1", fakeText)
	r.waitIdle(60 * time.Second)
	e.model("m1")
	r.waitIdle(60 * time.Second)
	old := leaked(r.take(), realMarks...)
	require.NotEmpty(t, old, "夹具没有造出旧的明文")
	t.Log("旧中转外发的明文", old)
	limited := map[string]int{"retain": 429, "consolidation": 429, "mental_model": 429}
	r.failWith(limited)
	e.oldRetain("oryn", "failed", "已放弃："+fakeText)
	require.Eventually(t, func() bool { return r.ops("oryn", "failed") == "2" }, 60*time.Second, 500*time.Millisecond)
	e.oldRetain("oryn", "queued", "排队中："+fakeText+"\n"+longPEM())
	time.Sleep(1500 * time.Millisecond)

	// 升级、限流恢复：排队的任务继续，已放弃的不会自己重试
	r.serve(e.svc.RelayHandler())
	r.take()
	r.failWith(nil)
	r.due()
	e.clean(t, "限流恢复后重试")
	assert.Equal(t, "1", r.sql("select count(*) from documents where id='queued'"))
	assert.Equal(t, "2", r.ops("oryn", "failed"), "已放弃的仍留着")
	r.call(e.key, http.MethodPost, "/v1/default/banks/oryn/operations/"+r.sql("select operation_id from async_operations where status='failed' and task_payload is not null limit 1")+"/retry", nil)
	e.clean(t, "手动重试已放弃的任务")
	assert.Equal(t, "0", r.ops("oryn", "failed"))

	// 出错与超时后的重试
	for name, st := range map[string]int{"出错": 500, "超时": hangs} {
		r.failWith(map[string]int{"retain": st})
		e.oldRetain("oryn", name, name+fakeText)
		time.Sleep(1500 * time.Millisecond)
		r.failWith(nil)
		if st == hangs {
			r.restart() // 正在跑时重启
		}
		e.clean(t, name+"后重试")
	}
	r.call(e.key, http.MethodPost, "/v1/default/banks/oryn/mental-models/m1/refresh", map[string]any{"mode": "full"})
	r.call(e.key, http.MethodPost, "/v1/default/banks/oryn/memories/recall", map[string]any{"query": fakeText})
	e.clean(t, "旧记忆再整理与召回")

	// 关闭总开关：三类后台任务都不外发，也不失败
	failed := r.ops("oryn", "failed")
	r.failWith(map[string]int{"consolidation": 429}) // 留一条没整理完的
	e.oldRetain("oryn", "unmerged", "待整理"+fakeText)
	require.Eventually(t, func() bool {
		return r.sql("select count(*) from async_operations where operation_type='consolidation' and status='pending' and retry_count > 0") == "1"
	}, 30*time.Second, 200*time.Millisecond)
	e.enable(t, false)
	r.failWith(nil)
	time.Sleep(time.Second) // 已在途中的那次收不回来
	r.take()
	e.oldRetain("oryn", "held", "关闭期间"+fakeText)
	r.call(e.key, http.MethodPost, "/v1/default/banks/oryn/mental-models/m1/refresh", map[string]any{"mode": "full"})
	e.quiet(t, 8*time.Second, "关闭总开关")
	pending := r.ops("oryn", "pending")
	for _, typ := range []string{"retain", "consolidation", "refresh_mental_model"} {
		assert.NotEqual(t, "0", r.sql("select count(*) from async_operations where status='pending' and operation_type='"+typ+"'"), typ)
	}
	st, err := e.svc.Status(context.Background())
	require.NoError(t, err)
	require.NotNil(t, st.Hold)
	assert.Equal(t, apigen.MemoryHoldDisabled, *st.Hold)
	assert.Equal(t, r.sql("select count(*) from async_operations where status='pending' and operation_type<>'batch_retain'"), fmt.Sprint(*st.PendingTasks))
	assert.EqualValues(t, 0, *st.FailedTasks)
	t.Log("关闭期间状态页：排队", *st.PendingTasks)
	for range 5 { // 比 Hindsight 的重试次数多
		r.due()
		time.Sleep(1500 * time.Millisecond)
	}
	e.quiet(t, 0, "关闭期间反复重试")
	r.restart()
	r.due()
	e.quiet(t, 6*time.Second, "关闭 + 重启 Hindsight")
	e.svc = memory.New(e.cfg)
	r.serve(e.svc.RelayHandler())
	r.due()
	e.quiet(t, 6*time.Second, "关闭 + 重启控制面")
	assert.Equal(t, failed, r.ops("oryn", "failed"), "推迟不耗重试次数")
	assert.Equal(t, pending, r.ops("oryn", "pending"), "任务都在")

	// 重新打开，但读不到密钥库：仍不发
	known := e.cfg.Secrets.(*fakeKnown)
	known.broken()
	e.enable(t, true)
	r.due()
	e.quiet(t, 6*time.Second, "读不到密钥库")
	known.err = nil
	time.Sleep(time.Second)
	r.due()
	e.clean(t, "重新打开")
	assert.Equal(t, "1", r.sql("select count(*) from documents where id='held'"))
	assert.Equal(t, failed, r.ops("oryn", "failed"))
}

// 只关主人记忆：它的后台任务停下，工程记忆照常；反过来打开时继续。attributed 为假是 compose.yaml 还没更新的情形。
func TestRealOwnerSwitch(t *testing.T) {
	for _, attributed := range []bool{true, false} {
		t.Run(fmt.Sprint("标明 bank=", attributed), func(t *testing.T) {
			e := newRealEnv(t, fmt.Sprint("HINDSIGHT_API_LLM_SEND_BANK_AS_USER=", attributed), fmt.Sprint("HINDSIGHT_API_RERANKER_SEND_BANK_AS_HEADER=", attributed))
			r := e.rig
			on := true
			e.svc.GateBank("oryn-owner", func(context.Context) bool { return on })
			for _, b := range []string{"oryn", "oryn-owner"} {
				r.call(e.key, http.MethodPut, "/v1/default/banks/"+b, map[string]any{})
			}
			on = false
			e.oldRetain("oryn-owner", "o1", "OWNERTEXT 主人住在海边")
			time.Sleep(4 * time.Second)
			e.oldRetain("oryn", "p1", "PROJECTTEXT 部署在三号机")
			require.Eventually(t, func() bool { return r.sql("select count(*) from documents where id='p1'") == "1" }, 60*time.Second, 300*time.Millisecond)
			time.Sleep(4 * time.Second)
			got := r.take()
			assert.NotEmpty(t, leaked(got, "PROJECTTEXT"), "工程记忆照常")
			assert.Empty(t, leaked(got, "OWNERTEXT"), "主人记忆不外发")
			assert.NotEqual(t, "0", r.ops("oryn-owner", "pending"))
			assert.Equal(t, "0", r.ops("oryn-owner", "failed"))
			on = true
			r.due()
			r.waitIdle(60 * time.Second)
			assert.NotEmpty(t, leaked(r.take(), "OWNERTEXT"), "打开后继续")
			assert.Equal(t, "0", r.ops("oryn-owner", "pending", "failed"))
		})
	}
}
