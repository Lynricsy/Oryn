package memory_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/memory"
)

func newBatchEnv(t *testing.T) *realEnv {
	e := newRealEnv(t, "HINDSIGHT_API_WORKER_TASK_RETRY_BACKOFF_SECONDS=2", "HINDSIGHT_API_LLM_MAX_RETRIES=1", "HINDSIGHT_API_BANK_STATS_CACHE_TTL_SECONDS=0",
		"HINDSIGHT_API_LLM_SEND_BANK_AS_USER=true", "HINDSIGHT_API_RERANKER_SEND_BANK_AS_HEADER=true")
	_, err := e.svc.Status(context.Background())
	require.NoError(t, err)
	return e
}

// long 造一份会切成多块的内容，每句都带标记。
func long(mark string) string {
	var b strings.Builder
	for i := range 700 {
		fmt.Fprintf(&b, "%s 第 %d 条：服务 web-%d 在凌晨部署。\n", mark, i, i)
	}
	return b.String()
}

// 一份很长的内容抽取到一半时改主意：停在第一批请求，改开关或删除，再放开。之后这份内容各种用途的新请求都是 0。
func TestRealStopMidway(t *testing.T) {
	e := newBatchEnv(t)
	r, ctx := e.rig, context.Background()
	on := e.project(t, "prj_on")
	settings := func(enabled bool) {
		_, err := e.svc.PutSettings(ctx, apigen.MemorySettingsUpdate{Enabled: enabled, HindsightURL: &r.hs})
		require.NoError(t, err)
	}
	for i, c := range []struct {
		name string
		stop func(project, doc string) error
		back func(project string) error // 非空表示停下的内容要能接着做完
	}{
		{"关项目", func(p, _ string) error { _, err := e.svc.PutProject(ctx, p, false); return err },
			func(p string) error { _, err := e.svc.PutProject(ctx, p, true); return err }},
		{"关总开关", func(string, string) error { settings(false); return nil }, func(string) error { settings(true); return nil }},
		{"删单条", func(_, d string) error { return e.svc.DeleteDocument(ctx, d) }, nil},
		{"忘线程", func(p, _ string) error { _, err := e.svc.ForgetThread(ctx, "T-"+p); return err }, nil},
		{"删项目", func(p, _ string) error {
			if _, err := e.st.DB.Exec(`DELETE FROM projects WHERE id = ?`, p); err != nil {
				return err
			}
			return e.svc.PurgeProject(ctx, p)
		}, nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			p, doc, mark := fmt.Sprint("prj_", i), fmt.Sprint("long", i), fmt.Sprintf("LONG%dX", i)
			gw := e.project(t, p)
			r.failWith(map[string]int{"retain": slow})
			write(t, gw, p, doc, long(mark))
			require.Eventually(t, func() bool { return r.seen() > 0 }, 30*time.Second, 20*time.Millisecond)
			require.NoError(t, c.stop(p, doc))
			time.Sleep(200 * time.Millisecond)
			t.Log("停下之前已发出", kinds(r.take()))
			r.failWith(nil)
			time.Sleep(5 * time.Second)
			if c.name != "关总开关" {
				write(t, on, "prj_on", doc+"-on", fmt.Sprintf("OPEN%dX 开着的项目", i))
			}
			var got []outbound
			for range 5 {
				r.stagger()
				_, err := e.st.DB.Exec(`UPDATE memory_tombstones SET next_attempt_at = 0`)
				require.NoError(t, err)
				_, err = e.svc.RetryTombstones(ctx)
				require.NoError(t, err)
				e.sync(t)
				got = append(got, r.take()...)
			}
			t.Log("停下之后", kinds(got), r.table())
			assert.Empty(t, leaked(got, mark), "这份内容不再有任何新请求")
			if c.name != "关总开关" {
				assert.NotEmpty(t, leaked(got, fmt.Sprintf("OPEN%dX", i)), "其他项目照常")
			}
			units := func() string { return r.sql("select count(*) from memory_units where text like '%" + mark + "%'") }
			if c.back == nil {
				assert.Equal(t, "0", units(), "写到一半的也清掉")
				assert.Equal(t, "0", r.sql("select count(*) from documents where id='"+doc+"'"))
				assert.Equal(t, "0", r.sql("select count(*) from async_operations where task_payload::text like '%"+mark+"%' and status<>'completed'"), r.table())
				return
			}
			require.NoError(t, c.back(p))
			for range 4 {
				r.stagger()
				e.sync(t)
			}
			r.waitIdle(2 * time.Minute)
			assert.NotEmpty(t, leaked(r.take(), mark), "重新打开后接着做")
			assert.Equal(t, "1", r.sql("select count(*) from documents where id='"+doc+"'"))
			assert.NotEqual(t, "0", units())
			assert.Equal(t, "0", r.ops("oryn", "failed", "pending"), r.table())
		})
	}
}

// 升级前留下的多条任务：一份都不发，不牵连别的项目；停下之后整个清掉，等着它的删除接着做完，别的任务与写成的记忆不动。
func TestRealOldBatchDropped(t *testing.T) {
	e := newBatchEnv(t)
	r, ctx := e.rig, context.Background()
	on := e.project(t, "prj_on")
	items := []any{}
	for _, d := range []string{"A", "B", "C"} {
		items = append(items, map[string]any{"document_id": "old" + d, "tags": []string{memory.ProjectTag("prj_on")}, "content": "BATCH" + d + "X 只有一句话", "metadata": map[string]any{"session_id": "old" + d}})
		_, err := e.st.DB.Exec(`INSERT INTO memory_documents (document_id, project_id, thread_id, created_at, updated_at) VALUES (?, 'prj_on', 'T-prj_on', 1, 1)`, "old"+d)
		require.NoError(t, err)
	}
	r.call(e.key, http.MethodPost, "/v1/default/banks/oryn/memories", map[string]any{"async": true, "items": items, "document_tags": []string{memory.ProjectTag("prj_on")}})
	write(t, on, "prj_on", "new1", long("OPENX"))
	t.Cleanup(func() { t.Log(r.table()) })
	require.Eventually(t, func() bool {
		// 与它同时在跑的可能被推迟一次
		r.sql("update async_operations set next_retry_at=now() where status='pending' and next_retry_at < now() + interval '1 day'")
		return r.sql("select count(*) from async_operations where status='pending' and next_retry_at > now() + interval '300 days'") == "1" &&
			r.sql("select string_agg(id, ',') from documents") == "new1" && r.ops("oryn", "processing") == "0"
	}, 30*time.Second, 2*time.Second)
	r.sql("insert into async_operations (operation_id, bank_id, operation_type, status, task_payload) select gen_random_uuid(), bank_id, operation_type, 'failed', " +
		"jsonb_set(task_payload, '{contents}', jsonb_build_array(jsonb_set(task_payload->'contents'->0, '{document_id}', '\"single\"'))) from async_operations where task_payload::text like '%BATCH%' limit 1")
	left := func() string {
		return r.sql("select string_agg(c->>'document_id', ',' order by c->>'document_id') from async_operations, jsonb_array_elements(task_payload->'contents') c where task_payload::text like '%BATCH%'")
	}
	require.Equal(t, "oldA,oldB,oldC,single", left())
	require.NoError(t, e.svc.DeleteDocument(ctx, "oldA"))
	pending, err := e.svc.ListPendingDeletes(ctx)
	require.NoError(t, err)
	require.Len(t, pending.Items, 1)
	assert.Contains(t, *pending.Items[0].LastError, "旧版本留下的任务", "如实说明")
	units := r.sql("select count(*) from memory_units")

	e.sync(t)
	assert.Equal(t, "single", left(), "只清掉多条的，普通的失败任务留着")
	_, err = e.svc.RetryTombstones(ctx)
	require.NoError(t, err)
	pending, err = e.svc.ListPendingDeletes(ctx)
	require.NoError(t, err)
	assert.Empty(t, pending.Items, "推迟着的删除接着做完")
	e.sync(t)
	st, err := e.svc.Status(ctx)
	require.NoError(t, err)
	assert.Nil(t, st.HeldBatches, "页面不再显示")
	t.Log(r.table())
	assert.EqualValues(t, 0, *st.PendingTasks)
	assert.EqualValues(t, 1, *st.FailedTasks)
	assert.Equal(t, units, r.sql("select count(*) from memory_units"), "写成的记忆不动")

	write(t, on, "prj_on", "new2", "NEWX 清掉之后照常写入")
	require.Eventually(t, func() bool { return r.sql("select count(*) from documents where id='new2'") == "1" }, 30*time.Second, time.Second)
	assert.Empty(t, leaked(r.take(), "BATCH"), "旧的多条任务不外发")
}

// 一批写入中途失败、控制面重启后整批重发：不漏、不多排任务、不为同一内容多请求；旧版晚到也不会盖掉新版。
func TestRealBatchRetry(t *testing.T) {
	e := newBatchEnv(t)
	r, ctx := e.rig, context.Background()
	u, err := url.Parse(r.hs)
	require.NoError(t, err)
	var fault atomic.Pointer[string]
	var writes atomic.Int64
	proxy := httputil.NewSingleHostReverseProxy(u)
	front := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if f := fault.Load(); f != nil && strings.HasSuffix(req.URL.Path, "/memories") && writes.Add(1) == 2 {
			switch *f {
			case "500":
				w.WriteHeader(http.StatusInternalServerError)
			case "限流":
				w.WriteHeader(http.StatusTooManyRequests)
			case "断线":
				panic(http.ErrAbortHandler)
			case "回执丢了":
				proxy.ServeHTTP(httptest.NewRecorder(), req)
				panic(http.ErrAbortHandler)
			}
			return
		}
		proxy.ServeHTTP(w, req)
	}))
	defer front.Close()
	gw := e.project(t, "prj_on")
	_, err = e.svc.PutSettings(ctx, apigen.MemorySettingsUpdate{Enabled: true, HindsightURL: &front.URL})
	require.NoError(t, err)
	post := func(items ...any) int {
		b, _ := json.Marshal(map[string]any{"async": true, "items": items})
		resp, err := http.Post(gw.URL+"/v1/default/banks/omp/memories", "application/json", bytes.NewReader(b))
		require.NoError(t, err)
		_, _ = io.Copy(io.Discard, resp.Body)
		_ = resp.Body.Close()
		return resp.StatusCode
	}
	item := func(doc, content string) map[string]any {
		return map[string]any{"document_id": doc, "content": content, "tags": []string{memory.ProjectTag("prj_on")}}
	}
	for i, mode := range []string{"500", "限流", "断线", "回执丢了"} {
		var batch []any
		for _, d := range []string{"a", "b", "c"} {
			batch = append(batch, item(fmt.Sprint(d, i), fmt.Sprintf("PART%d%sX 说明", i, d)))
		}
		writes.Store(0)
		fault.Store(&mode)
		assert.GreaterOrEqual(t, post(batch...), 500*min(1, len(mode))-100, mode+"：没写全不能算成功")
		fault.Store(nil)
		e.svc = memory.New(e.cfg) // 控制面重启：不靠内存里的记录
		gw = e.thread(t, "T-prj_on", "prj_on")
		assert.Equal(t, http.StatusOK, post(batch...), mode)
		assert.Equal(t, http.StatusOK, post(batch...), mode)
		r.waitIdle(time.Minute)
		got := r.take()
		for _, d := range []string{"a", "b", "c"} {
			m := fmt.Sprintf("PART%d%sX", i, d)
			assert.Equal(t, 1, leaked(got, m)["retain"], mode+" "+m+" 只抽取一次")
			assert.Equal(t, "1", r.sql("select count(*) from async_operations where operation_type='retain' and task_payload::text like '%"+m+"%'"), mode+" "+m)
			assert.Equal(t, "1", r.sql(fmt.Sprintf("select count(*) from documents where id='%s%d'", d, i)), mode)
		}
	}

	// 同一份内容的旧版被推迟，新版先写完
	r.failWith(map[string]int{"retain": 429})
	require.Equal(t, http.StatusOK, post(item("v", "VERSION1X 旧版")))
	time.Sleep(3 * time.Second)
	r.failWith(nil)
	r.sql("update async_operations set next_retry_at = now() + interval '1 hour' where status='pending'")
	require.Equal(t, http.StatusOK, post(item("v", "VERSION2X 新版")))
	require.Eventually(t, func() bool { return r.sql("select count(*) from documents where id='v'") == "1" }, time.Minute, 200*time.Millisecond)
	r.due()
	r.waitIdle(time.Minute)
	assert.Contains(t, r.sql("select original_text from documents where id='v'"), "VERSION2X", "旧版不盖掉新版")
}
