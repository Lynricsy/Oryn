package memory_test

import (
	"context"
	"fmt"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
)

// kill 立即停下 Hindsight，等于 `docker compose stop -t 0`。
func (r *realRig) kill() {
	_ = r.proc.Process.Kill()
	_ = r.proc.Wait()
	r.proc = nil
}

// file 对 Hindsight 的库执行 deploy/hindsight 下的脚本，返回不带表头的输出。
func (r *realRig) file(name string) string {
	r.t.Helper()
	out, err := exec.Command("psql", r.dsn, "-XAtq", "-f", filepath.Join("../../deploy/hindsight", name)).CombinedOutput()
	require.NoError(r.t, err, string(out))
	return string(out)
}

const releaseHeld = `UPDATE async_operations o SET next_retry_at = h.next_retry_at FROM oryn_held_writes h
WHERE h.operation_id = o.operation_id AND o.status = 'pending' AND h.documents <= 1`

// 升级步骤：强停在不同位置 → 扣住 → 启动、重启都不发旧写入 → Hindsight 停着时忘掉、删除 → 总开关关着启动也能删完 → 放行后只有没忘掉的写完。
func TestRealHeldWrites(t *testing.T) {
	e := newBatchEnv(t)
	r, ctx := e.rig, context.Background()
	settings := func(on bool) {
		_, err := e.svc.PutSettings(ctx, apigen.MemorySettingsUpdate{Enabled: on, HindsightURL: &r.hs})
		require.NoError(t, err)
	}
	keep := e.project(t, "prj_keep")
	write(t, keep, "prj_keep", "kept", "KEPTX 早就写好的记忆")
	r.waitIdle(90 * time.Second)
	units := func(mark string) string {
		return r.sql("select count(*) from memory_units where text like '%" + mark + "%'")
	}
	require.NotEqual(t, "0", units("KEPTX"))

	// 强停落在四个位置：刚领走、已抽取还没入库、已入库、还在排队（两条：一条先单独放行，一条作对照）
	marks := []string{}
	for i, stage := range []string{"retain", "embed", "stored", "queued", "queued"} {
		mark := fmt.Sprintf("HELD%dX", i)
		marks = append(marks, mark)
		gw := e.project(t, fmt.Sprint("prj_h", i))
		r.take()
		switch stage {
		case "stored":
			r.failWith(nil)
		case "queued":
			r.kill()
			r.launch()
			r.failWith(map[string]int{"*": slow})
		default:
			r.failWith(map[string]int{stage: slow})
		}
		write(t, gw, fmt.Sprint("prj_h", i), fmt.Sprint("held", i), mark+" 旧版留下的内容")
		require.Eventually(t, func() bool {
			switch stage {
			case "stored":
				return units(mark) != "0" || r.sql("select count(*) from documents where id='held2'") != "0"
			case "queued":
				return true
			}
			return kinds(r.take())[stage] > 0
		}, 60*time.Second, 10*time.Millisecond, stage)
		r.kill()
		t.Log("强停在", stage, r.table())
		r.failWith(nil)
		assert.Contains(t, r.file("hold-writes.sql"), "|0")
		assert.Equal(t, "0|0\n", r.file("check-held-writes.sql"))
		r.launch()
	}
	held2 := r.sql("select count(*) from oryn_held_writes join async_operations o using (operation_id) where o.task_payload::text like '%HELD2X%'")
	total := r.sql("select count(*) from oryn_held_writes")
	r.restart()
	r.take()
	time.Sleep(20 * time.Second)
	got := r.take()
	assert.Empty(t, kinds(got)["retain"], "扣住的写入启动、重启都不发")
	assert.Equal(t, "0", r.file("check-held-writes.sql")[:1], r.table())
	assert.Equal(t, total, r.sql("select count(*) from oryn_held_writes h join async_operations o using (operation_id)"), "任务都还在")
	assert.NotEqual(t, "0", units("KEPTX"), "已有的记忆不动")

	// 新消息照常写入；多份任务由中转拦住，SQL 只登记
	write(t, keep, "prj_keep", "fresh", "FRESHX 升级之后的内容")
	r.waitIdle(90 * time.Second)
	assert.NotEqual(t, "0", units("FRESHX"))

	// Hindsight 停着时：忘掉 0、删项目 1；关着 2；3 不动作对照
	r.kill()
	_, err := e.svc.ForgetThread(ctx, "T-prj_h0")
	require.NoError(t, err)
	_, err = e.st.DB.Exec(`DELETE FROM projects WHERE id = 'prj_h1'`)
	require.NoError(t, err)
	_ = e.svc.PurgeProject(ctx, "prj_h1") // 停着，留给重试
	e.toggle(t, "prj_h2", false)
	settings(false)
	r.take()
	r.launch()
	clean := func() {
		_, err := e.st.DB.Exec(`UPDATE memory_tombstones SET next_attempt_at = 0`)
		require.NoError(t, err)
		_, err = e.svc.RetryTombstones(ctx)
		require.NoError(t, err)
	}
	require.Eventually(t, func() bool {
		clean()
		var n int
		require.NoError(t, e.st.DB.QueryRow(`SELECT count(*) FROM memory_tombstones`).Scan(&n))
		return n == 0
	}, 60*time.Second, time.Second, "总开关关着也删得完")
	assert.Empty(t, kinds(r.take()), "打开总开关之前从启动起一次外发都没有")

	// 放行，再重启一次
	settings(true)
	r.sql(releaseHeld + ` AND o.task_payload::text LIKE '%"held3"%'`) // 先只放行一个线程的
	r.restart()
	for range 3 {
		r.stagger()
	}
	r.waitIdle(60 * time.Second)
	got = r.take()
	assert.NotEmpty(t, leaked(got, marks[3]), "单独放行的写完")
	for _, m := range []string{marks[0], marks[1], marks[2], marks[4]} {
		assert.Empty(t, leaked(got, m), "没放行的不发："+m)
	}
	r.kill()
	r.sql(releaseHeld)
	assert.Equal(t, "0", r.sql(`select count(*) from oryn_held_writes h join async_operations o using (operation_id)
where o.status='pending' and h.documents <= 1 and o.next_retry_at is distinct from h.next_retry_at`), "原来的时间原样改回")
	r.launch()
	for range 6 {
		r.stagger()
		e.sync(t)
		clean()
	}
	r.waitIdle(60 * time.Second)
	got = r.take()
	assert.Empty(t, leaked(got, marks[3]), "先放行的那条不重复写")
	for i, m := range marks {
		if i == 3 {
			continue
		}
		if i < 3 {
			assert.Empty(t, leaked(got, m), "忘掉、删除、关掉的不发："+m)
		} else {
			assert.NotEmpty(t, leaked(got, m), "没忘掉的照常写完")
			assert.NotEqual(t, "0", units(m))
		}
	}
	for _, m := range marks[:2] {
		assert.Equal(t, "0", units(m), "没有写回来")
		assert.Equal(t, "0", r.sql("select count(*) from async_operations where task_payload::text like '%"+m+"%'"), "任务里的内容也清掉了")
	}
	t.Log("强停时 HELD2X 是否还没收尾", held2)
	assert.Equal(t, held2, r.sql("select count(*) from async_operations where status='pending' and task_payload::text like '%HELD2X%'"), "关着的项目：任务留着")
	assert.NotEqual(t, "0", units("KEPTX"))
}
