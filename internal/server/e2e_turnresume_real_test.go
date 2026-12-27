package server

import (
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
)

// 收尾之后顾问插话、agent 又改文件，用真实 omp 与它自己的顾问核对。模型端扮演主 agent 与顾问两边。

type resumeRig struct {
	*resendRig
	llm *doLLM
	orb string
}

func newResumeRig(t *testing.T) *resumeRig {
	llm := &doLLM{advice: make(chan string)}
	r := &resumeRig{resendRig: newRealRig(t, llm), llm: llm}
	(&m16Env{stack: r.stack}).raw(t, "PUT", "/api/v1/agent-config/files/config.yml",
		"modelRoles:\n  default: fake/fake-model\n  advisor: fake/fake-model\nadvisor:\n  enabled: true\n", 200)
	r.create()
	r.orb = r.idle(r.id).OrbID
	r.git("init", "-q", "-b", "main")
	return r
}

func (r *resumeRig) dir() string { return filepath.Join(r.drv.HomeDir(r.orb), "workspace") }

func (r *resumeRig) git(args ...string) {
	r.t.Helper()
	require.NoError(r.t, os.MkdirAll(r.dir(), 0o755))
	out, err := exec.Command("git", append([]string{"-c", "user.name=T", "-c", "user.email=t@example.com", "-C", r.dir()}, args...)...).CombinedOutput()
	require.NoError(r.t, err, "%s", out)
}

func (r *resumeRig) write(p, s string) {
	r.t.Helper()
	require.NoError(r.t, os.MkdirAll(filepath.Dir(filepath.Join(r.dir(), p)), 0o755))
	require.NoError(r.t, os.WriteFile(filepath.Join(r.dir(), p), []byte(s), 0o644))
}

// files 是工作区里每个文件的权限与内容。
func (r *resumeRig) files() map[string]string {
	r.t.Helper()
	out := map[string]string{}
	require.NoError(r.t, filepath.WalkDir(r.dir(), func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			if d != nil && d.Name() == ".git" {
				return fs.SkipDir
			}
			return err
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		st, err := d.Info()
		rel, _ := filepath.Rel(r.dir(), p)
		out[rel] = st.Mode().String() + "\n" + string(b)
		return err
	}))
	return out
}

func (r *resumeRig) has(p string) func() bool {
	return func() bool { _, err := os.Stat(filepath.Join(r.dir(), p)); return err == nil }
}

// turns 是有快照的各轮，按先后；一轮只有主仓库。
func (r *resumeRig) turns() []apigen.GitTurn {
	r.t.Helper()
	var list apigen.GitTurnList
	r.rest("GET", "/api/v1/orbs/"+r.orb+"/git/turns?thread="+r.id, nil, &list, 200)
	return list.Turns
}

// sealed 等 turn 收好尾，改动正好是 n 个文件。
func (r *resumeRig) sealed(turn string, n int) {
	r.t.Helper()
	var last apigen.GitTurn
	ok := assert.Eventually(r.t, func() bool {
		for _, g := range r.turns() {
			if g.Turn == turn {
				last = g
				return g.Repos[0].Reason == nil && g.Repos[0].Files == n
			}
		}
		return false
	}, 30*time.Second, 50*time.Millisecond)
	if !ok {
		reason, files := "", -1
		if len(last.Repos) > 0 {
			if last.Repos[0].Reason != nil {
				reason = string(*last.Repos[0].Reason)
			}
			files = last.Repos[0].Files
		}
		r.t.Fatalf("%s 没有收好尾：原因 %q，%d 个文件，想要 %d 个", turn, reason, files, n)
	}
}

// say 发一条消息，返回这一轮的编号。
func (r *resumeRig) say(text string) string {
	r.t.Helper()
	had := len(r.turns())
	r.prompt(r.id, text)
	var turns []apigen.GitTurn
	require.Eventually(r.t, func() bool { turns = r.turns(); return len(turns) > had }, 30*time.Second, 50*time.Millisecond)
	return turns[len(turns)-1].Turn
}

func (r *resumeRig) poke(note string) {
	r.t.Helper()
	select {
	case r.llm.advice <- note:
	case <-time.After(30 * time.Second):
		r.t.Fatal("顾问没有在看")
	}
}

func (r *resumeRig) undo(turn string) apigen.TurnUndoRecord {
	r.t.Helper()
	api := "/api/v1/orbs/" + r.orb + "/git/turn-undo"
	var p apigen.TurnUndoPreview
	r.rest("POST", api+"/preview?thread="+r.id, apigen.TurnUndoPreviewRequest{Turns: []string{turn}}, &p, 200)
	req := apigen.TurnUndoRequest{Turns: []string{turn}, Token: p.Token, Select: []apigen.TurnUndoSelection{{}}}
	for _, it := range p.Repos[0].Items {
		require.Equal(r.t, apigen.TurnUndoReady, it.Status, it.File.Path)
		req.Select[0].Paths = append(req.Select[0].Paths, it.File.Path)
	}
	var rec apigen.TurnUndoRecord
	r.rest("POST", api+"?thread="+r.id, req, &rec, 200)
	return rec
}

// 结论写完、收好尾之后，顾问连插两次话，agent 每次都又改文件：都算这一轮，一次撤回后工作区与这一轮开始前逐字节一致；
// 下一轮照常能撤。改到一半冻结再唤醒、搬到新环境、释放后再恢复之后也一样。
// 用例名不能再长：它进临时目录名，本机控制口的套接字路径会超出系统上限。
func TestE2ETurnResumeRealOmp(t *testing.T) {
	r := newResumeRig(t)
	sameHome(t)
	r.write("a.txt", "1\n")
	r.write("gone.txt", "bye\n")
	r.git("add", ".")
	r.git("commit", "-qm", "base")
	r.write("a.txt", "主人没提交的\r\n改动")
	r.write("draft.txt", "没跟踪\n")
	before := r.files()

	turn := r.say("DO(echo 2 >> a.txt)")
	r.sealed(turn, 1)
	r.write("mine.txt", "结论之后主人自己写的\n")
	r.poke("漏了测试 DO(mkdir -p test; echo t > test/new.txt; rm gone.txt)")
	require.Eventually(t, r.has("test/new.txt"), 30*time.Second, 20*time.Millisecond, "顾问插话后 agent 接着改")
	r.sealed(turn, 3)
	r.poke("脚本要能执行 DO(echo x > run.sh; while [ ! -f ../go ]; do sleep 0.05; done; chmod +x run.sh; echo 3 >> a.txt; echo more >> draft.txt)")
	require.Eventually(t, r.has("run.sh"), 30*time.Second, 20*time.Millisecond)
	th := r.waitThread(r.id, 10*time.Second, func(v threadView) bool { return v.OrbID != "" })
	r.freeze(th)
	time.Sleep(11 * time.Second) // 比拍一次的时限还长
	r.wake(th)
	r.write("../go", "")
	r.sealed(turn, 5)
	after := r.files()
	before["mine.txt"] = after["mine.txt"]

	next := r.say("DO(echo n > next.txt)")
	require.NotEqual(t, turn, next)
	r.sealed(next, 1)
	r.sealed(turn, 5)
	r.undo(next)
	assert.Equal(t, after, r.files())

	old := r.orb
	r.idle(r.id)
	r.rest("POST", "/api/v1/orbs/"+old+"/swap", map[string]any{"type": "medium"}, nil, 202)
	r.orb = r.waitThread(r.id, 120*time.Second, func(v threadView) bool { return v.OrbID != "" && v.OrbID != old }).OrbID
	r.idle(r.id)
	require.Equal(t, after, r.files())
	r.sealed(turn, 5)

	r.rest("POST", "/api/v1/orbs/"+r.orb+"/pause", map[string]string{"mode": "stop"}, nil, 202)
	r.waitOrb(r.orb, func(o apigen.Orb) bool { return o.State == apigen.OrbStateStopped }, "停机")
	require.Eventually(t, func() bool { return len(pidsUnder(r.drv.HomeDir(r.orb))) == 0 }, 90*time.Second, 20*time.Millisecond, "omp 没有退出")
	r.reclaim(r.id)
	r.rest("POST", "/api/v1/threads/"+r.id+"/workspace/restore", nil, nil, 202)
	r.orb = r.waitThread(r.id, 120*time.Second, func(v threadView) bool { return v.OrbID != "" }).OrbID
	r.idle(r.id)
	require.Equal(t, after, r.files())
	r.sealed(turn, 5)
	rec := r.undo(turn)
	assert.Equal(t, before, r.files(), "撤回后与这一轮开始前逐字节一致，主人在两段之间写的留着")
	var res apigen.TurnUndoRestoreResult
	r.rest("POST", "/api/v1/orbs/"+r.orb+"/git/turn-undo/restore?thread="+r.id, apigen.TurnUndoRestoreRequest{ID: rec.ID}, &res, 200)
	assert.Equal(t, after, r.files(), "恢复后回到撤回前")
}

// 收尾之后才被后台的常驻服务叫醒，又改了文件：也算这一轮。
func TestE2ETurnResumeServiceRealOmp(t *testing.T) {
	r := newResumeRig(t)
	r.write("a.txt", "1\n")
	r.write("../svc.sh", "sleep 5; echo 'WAKE DO(echo 2 > a.txt; echo w > woke.txt)'; sleep 300\n")
	r.git("add", "a.txt")
	r.git("commit", "-qm", "base")
	before := r.files()
	turn := r.say("DO(svc sh ../svc.sh)")
	r.sealed(turn, 0)
	require.False(t, r.has("woke.txt")(), "先收尾，后唤醒")
	require.Eventually(t, r.has("woke.txt"), 30*time.Second, 20*time.Millisecond)
	r.sealed(turn, 2)
	r.undo(turn)
	assert.Equal(t, before, r.files())
}

// 又动起来的那一段还没收尾，环境就被强杀：这一轮说「没拍完」，不能拿前一段当整轮。
func TestE2ETurnResumeKilledRealOmp(t *testing.T) {
	r := newResumeRig(t)
	r.write("a.txt", "1\n")
	r.git("add", ".")
	r.git("commit", "-qm", "base")
	turn := r.say("DO(echo 2 >> a.txt)")
	r.sealed(turn, 1)
	r.poke("还差一个 DO(echo late > late.txt; sleep 300)")
	require.Eventually(t, r.has("late.txt"), 30*time.Second, 20*time.Millisecond)
	state := func() string {
		for _, g := range r.turns() {
			if g.Turn == turn && g.Repos[0].Reason != nil {
				return string(*g.Repos[0].Reason)
			}
		}
		return ""
	}
	assert.Equal(t, string(apigen.TurnUndoIncomplete), state())
	r.killOrb()
	require.Eventually(t, func() bool { return !r.srv.Orbs.Connected(r.orb) }, 10*time.Second, 5*time.Millisecond)
	require.Eventually(t, func() bool { return r.srv.Orbs.Connected(r.orb) }, 90*time.Second, 50*time.Millisecond)
	assert.Equal(t, string(apigen.TurnUndoIncomplete), state())
}
