package orbdrt

import (
	"context"
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/link"
)

// probeSessionLines 是 fakeomp 能打开的会话文件内容：标题槽、会话头与一条消息（每行以 \n 结尾）。
func probeSessionLines(id string) string {
	return `{"type":"title","v":1,"title":"","updatedAt":"2026-12-01T00:00:00.000Z"}` + "\n" +
		`{"type":"session","version":3,"id":"` + id + `","timestamp":"2026-12-01T00:00:00.000Z","cwd":"/w"}` + "\n" +
		`{"type":"message","id":"aaaa0001","parentId":null,"timestamp":"2026-12-01T00:00:01.000Z","message":{"role":"user","content":"hi"}}` + "\n"
}

// snapshotTree 读出 root 下全部普通文件的字节（相对路径 → 内容）与符号链接的目标。
func snapshotTree(t *testing.T, root string) map[string]string {
	t.Helper()
	out := map[string]string{}
	require.NoError(t, filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(root, p)
		switch {
		case d.Type()&fs.ModeSymlink != 0:
			target, err := os.Readlink(p)
			out[rel] = "-> " + target
			return err
		case d.IsDir():
			out[rel+"/"] = ""
		default:
			b, err := os.ReadFile(p)
			out[rel] = string(b)
			return err
		}
		return nil
	}))
	return out
}

func cursorAt(file string, off int) apigen.LinkCtlEntryCursor {
	return apigen.LinkCtlEntryCursor{File: file, Offset: int64(off)}
}

// M37 S5：swap.probe 对每个线程核对游标并在会话副本上打开会话；不通过的线程各自给出原因，
// 探测结束后副本被删除、真实会话目录逐字节不变、登记表与线程表不变。
func TestSwapProbe(t *testing.T) {
	cp := newFakeCP(t)
	rt := startRuntime(t, cp, nil)
	threadsDir := filepath.Join(rt.home, ".oryn", "threads")
	write := func(thread string, files map[string]string) {
		for name, content := range files {
			p := filepath.Join(threadsDir, thread, filepath.FromSlash(name))
			require.NoError(t, os.MkdirAll(filepath.Dir(p), 0o755))
			require.NoError(t, os.WriteFile(p, []byte(content), 0o644))
		}
	}
	const (
		oldMain = "2026-12-01T00-00-00-000Z_01938000-0000-7000-8000-000000000001.jsonl"
		newMain = "2026-12-02T00-00-00-000Z_01938000-0000-7000-8000-000000000002.jsonl"
		subFile = "2026-12-02T00-00-00-000Z_01938000-0000-7000-8000-000000000002/0-Task.jsonl"
	)
	oldBody := probeSessionLines("01938000-0000-7000-8000-000000000001")
	newBody := probeSessionLines("01938000-0000-7000-8000-000000000002")
	subBody := probeSessionLines("01938000-0000-7000-8000-000000000003")

	// T-ok：两个主会话文件（较新的那个是续传对象）、子 agent 产物与旁路数据、指向会话文件的符号链接。
	write("T-ok", map[string]string{oldMain: oldBody, newMain: newBody, subFile: subBody, "local/notes.md": "x"})
	require.NoError(t, os.Symlink(newMain, filepath.Join(threadsDir, "T-ok", "latest")))
	// T-missing：游标文件不存在。
	write("T-missing", map[string]string{newMain: newBody})
	// T-short：文件短于游标。
	write("T-short", map[string]string{newMain: newBody})
	// T-mid：游标落在一行中间。
	write("T-mid", map[string]string{newMain: newBody})
	// T-open：没有会话头的文件，fakeomp 的 open_session 失败。
	broken := `{"type":"message","id":"aaaa0001","message":{"role":"user","content":"hi"}}` + "\n"
	write("T-open", map[string]string{newMain: broken})
	// T-stale：盘上有比游标更新的主会话文件，omp 打开的不是转录续接的那个。
	write("T-stale", map[string]string{oldMain: oldBody, newMain: newBody})

	params := apigen.LinkCtlSwapProbeParams{Threads: []apigen.LinkCtlSwapProbeThread{
		{ThreadID: "T-ok", SessionDir: "~/.oryn/threads/T-ok", Cursors: []apigen.LinkCtlEntryCursor{
			cursorAt(oldMain, len(oldBody)), cursorAt(newMain, len(newBody)), cursorAt(subFile, len(subBody)),
		}},
		{ThreadID: "T-missing", SessionDir: "~/.oryn/threads/T-missing", Cursors: []apigen.LinkCtlEntryCursor{
			cursorAt(newMain, len(newBody)), cursorAt("gone.jsonl", 10),
		}},
		{ThreadID: "T-short", SessionDir: "~/.oryn/threads/T-short", Cursors: []apigen.LinkCtlEntryCursor{cursorAt(newMain, len(newBody)+100)}},
		{ThreadID: "T-mid", SessionDir: "~/.oryn/threads/T-mid", Cursors: []apigen.LinkCtlEntryCursor{cursorAt(newMain, len(newBody)-5)}},
		{ThreadID: "T-open", SessionDir: "~/.oryn/threads/T-open", Cursors: []apigen.LinkCtlEntryCursor{cursorAt(newMain, len(broken))}},
		{ThreadID: "T-stale", SessionDir: "~/.oryn/threads/T-stale", Cursors: []apigen.LinkCtlEntryCursor{cursorAt(oldMain, len(oldBody))}},
	}}

	before := snapshotTree(t, threadsDir)
	regBefore := rt.reg.list()
	// fakeomp 把启动参数与环境转储到 $HOME/.omp/logs/.fakeomp-dump/<ORYN_THREAD_ID>.json。
	dumps := filepath.Join(rt.home, ".omp", "logs", ".fakeomp-dump")
	require.NoError(t, os.MkdirAll(dumps, 0o755))

	var res apigen.LinkCtlSwapProbeResult
	require.NoError(t, cp.call(t, string(apigen.MethodSwapProbe), params, &res))
	require.Len(t, res.Threads, len(params.Threads))
	byID := map[string]apigen.LinkCtlSwapProbeThreadResult{}
	for i, r := range res.Threads {
		assert.Equal(t, params.Threads[i].ThreadID, r.ThreadID, "结果与参数顺序一致")
		byID[r.ThreadID] = r
	}

	ok := byID["T-ok"]
	assert.True(t, ok.Ok, "%+v", ok)
	assert.Nil(t, ok.Reason)
	require.NotNil(t, ok.SessionFile)
	assert.Equal(t, newMain, *ok.SessionFile)

	reason := func(id string) apigen.LinkCtlSwapProbeReason {
		r := byID[id]
		assert.False(t, r.Ok, id)
		require.NotNil(t, r.Reason, id)
		require.NotNil(t, r.Detail, id)
		return *r.Reason
	}
	assert.Equal(t, apigen.SwapProbeCursorFileMissing, reason("T-missing"))
	assert.Contains(t, *byID["T-missing"].Detail, "gone.jsonl")
	assert.Equal(t, apigen.SwapProbeCursorBeyondEOF, reason("T-short"))
	assert.Equal(t, apigen.SwapProbeCursorMidLine, reason("T-mid"))
	assert.Equal(t, apigen.SwapProbeOpenFailed, reason("T-open"))
	assert.Contains(t, *byID["T-open"].Detail, "missing session header")
	assert.Equal(t, apigen.SwapProbeSessionMismatch, reason("T-stale"))
	require.NotNil(t, byID["T-stale"].SessionFile)
	assert.Equal(t, newMain, *byID["T-stale"].SessionFile)

	// 真实会话目录逐字节不变；副本（连同暂存目录）已删除；登记表与线程表不变。
	assert.Equal(t, before, snapshotTree(t, threadsDir))
	ents, err := os.ReadDir(filepath.Join(rt.tmpDir(), "swap-probe"))
	require.NoError(t, err)
	assert.Empty(t, ents, "副本已删除")
	assert.Equal(t, regBefore, rt.reg.list())
	for _, th := range params.Threads {
		assert.Nil(t, rt.lookupThread(th.ThreadID), th.ThreadID)
	}

	// 探测进程用的是 agent.start 的 orb 形态参数，会话目录换成副本。
	b, err := os.ReadFile(filepath.Join(dumps, "T-ok.json"))
	require.NoError(t, err)
	var dump struct {
		Args []string          `json:"args"`
		Env  map[string]string `json:"env"`
	}
	require.NoError(t, json.Unmarshal(b, &dump))
	want := rt.orbAgentArgs(map[string]string{}, rt.currentWorkdir(), rt.swapProbeDir("T-ok"), "")
	assert.Equal(t, want, dump.Args)
	assert.Equal(t, "T-ok", dump.Env["ORYN_THREAD_ID"])
	assert.Equal(t, "1", dump.Env["PI_RPC_EMIT_TITLE"])
}

// 会话目录还不存在（线程没起过 agent、没有游标）时在空副本上打开新会话；参数不合法时整次请求回 invalid_params。
func TestSwapProbeEmptyAndInvalid(t *testing.T) {
	cp := newFakeCP(t)
	rt := startRuntime(t, cp, nil)

	var res apigen.LinkCtlSwapProbeResult
	require.NoError(t, cp.call(t, string(apigen.MethodSwapProbe), apigen.LinkCtlSwapProbeParams{Threads: []apigen.LinkCtlSwapProbeThread{
		{ThreadID: "T-new", SessionDir: "~/.oryn/threads/T-new", Cursors: []apigen.LinkCtlEntryCursor{}},
	}}, &res))
	require.Len(t, res.Threads, 1)
	assert.True(t, res.Threads[0].Ok, "%+v", res.Threads[0])
	require.NotNil(t, res.Threads[0].SessionFile)
	assert.NoDirExists(t, filepath.Join(rt.home, ".oryn", "threads", "T-new"), "不在真实位置建会话目录")
	assert.NoDirExists(t, rt.swapProbeDir("T-new"))

	var ce *link.CtlError
	for _, th := range []apigen.LinkCtlSwapProbeThread{
		{ThreadID: "../x", SessionDir: "~/.oryn/threads/x"},
		{ThreadID: "T-x", SessionDir: "/etc"},
		{ThreadID: "T-x", SessionDir: "~/.oryn/threads/T-x", Cursors: []apigen.LinkCtlEntryCursor{cursorAt("../escape.jsonl", 0)}},
		{ThreadID: "T-x", SessionDir: "~/.oryn/threads/T-x", Cursors: []apigen.LinkCtlEntryCursor{cursorAt("/abs.jsonl", 0)}},
	} {
		err := cp.call(t, string(apigen.MethodSwapProbe), apigen.LinkCtlSwapProbeParams{Threads: []apigen.LinkCtlSwapProbeThread{th}}, nil)
		require.ErrorAs(t, err, &ce, "%+v", th)
		assert.Equal(t, link.CodeInvalidParams, ce.Code)
	}

	// 另一个探测在途时回 busy。
	probe := apigen.LinkCtlSwapProbeParams{Threads: []apigen.LinkCtlSwapProbeThread{
		{ThreadID: "T-y", SessionDir: "~/.oryn/threads/T-y", Cursors: []apigen.LinkCtlEntryCursor{}},
	}}
	rt.swapProbeMu.Lock()
	err := cp.call(t, string(apigen.MethodSwapProbe), probe, nil)
	rt.swapProbeMu.Unlock()
	require.ErrorAs(t, err, &ce)
	assert.Equal(t, link.CodeBusy, ce.Code)

	// 时限已到：尚未探测的线程 reason=timeout，不拉起 omp、不留副本。
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	res, err = rt.swapProbe(ctx, probe)
	require.NoError(t, err)
	require.Len(t, res.Threads, 1)
	assert.False(t, res.Threads[0].Ok)
	require.NotNil(t, res.Threads[0].Reason)
	assert.Equal(t, apigen.SwapProbeTimeout, *res.Threads[0].Reason)
	assert.NoDirExists(t, rt.swapProbeDir("T-y"))
}
