package cfgkeep

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/agentcfg"
	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

const (
	global  = apigen.ConfigApplyGlobal
	project = apigen.ConfigApplyProject
	prj     = "prj_01MAAAAAAAAAAAAAAAAAAAAAAA"
)

type applyEnv struct {
	*env
	g, p *agentcfg.Home
}

// newApplyEnv 的线程 A 属于一个项目，线程 B 不属于。
func newApplyEnv(t *testing.T) *applyEnv {
	e := &applyEnv{env: newEnv(t)}
	var err error
	e.g, err = agentcfg.NewHome(e.dir)
	require.NoError(t, err)
	projects, err := agentcfg.NewProjectHomes(e.dir)
	require.NoError(t, err)
	e.p, err = projects.For(prj)
	require.NoError(t, err)
	e.cfg.Global, e.cfg.Projects = e.g, projects
	e.cfg.Reach = func(_ context.Context, projectID string) (int, int, error) { return len(projectID), 2, nil }
	e.exec(`INSERT INTO projects (id, name, created_at, updated_at) VALUES (?, 'demo', 1, 1)`, prj)
	e.exec(`UPDATE threads SET project_id = ? WHERE id = ?`, prj, thrA)
	return e
}

func (e *applyEnv) put(h *agentcfg.Home, path, content string) {
	e.t.Helper()
	_, err := h.Put(e.t.Context(), path, []byte(content), 0, nil)
	require.NoError(e.t, err)
}

func (e *applyEnv) get(h *agentcfg.Home, path string) string {
	e.t.Helper()
	b, fi, err := read(h, path)
	require.NoError(e.t, err)
	if fi.SHA256 == "" {
		return "（没有）"
	}
	return string(b)
}

func (e *applyEnv) thread(id string) db.Thread {
	e.t.Helper()
	th, err := e.st.Reader().GetThread(e.t.Context(), id)
	require.NoError(e.t, err)
	return th
}

// copy 留一份底，返回它的 id。
func (e *applyEnv) copy(f apigen.LinkCtlConfigKeepFile) string {
	e.t.Helper()
	require.NotNil(e.t, e.keep("orb-1", f).Files[0].Sha256)
	for _, c := range e.list(thrA).Copies {
		if c.Path == f.Path {
			return c.ID
		}
	}
	e.t.Fatalf("没有 %s 的留底", f.Path)
	return ""
}

func (e *applyEnv) preview(id string, target apigen.ConfigApplyTarget) apigen.ConfigApplyPreview {
	e.t.Helper()
	out, err := e.Preview(e.t.Context(), e.thread(thrA), id, target)
	require.NoError(e.t, err)
	return out
}

func (e *applyEnv) apply(id string, target apigen.ConfigApplyTarget, accept ...int) string {
	e.t.Helper()
	out, projectID, err := e.Apply(e.t.Context(), e.thread(thrA), id,
		apigen.ConfigApplyRequest{Target: target, Revision: e.preview(id, target).Revision, Accept: accept})
	require.NoError(e.t, err)
	assert.Equal(e.t, target == project, projectID == prj)
	return out.ID
}

func created(path, content string) apigen.LinkCtlConfigKeepFile {
	return apigen.LinkCtlConfigKeepFile{Path: path, Kind: apigen.ConfigCopyCreated, ContentB64: new(b64(content))}
}

func text(p *string) string {
	if p == nil {
		return "（没有）"
	}
	return *p
}

func changes(p apigen.ConfigApplyPreview) [][2]string {
	out := [][2]string{}
	for _, c := range p.Changes {
		out = append(out, [2]string{text(c.Current), text(c.Next)})
	}
	return out
}

// 全局在此期间也改过：没碰过的地方直接可用，两边都改的标出来由主人选；没选的保持全局现在的内容。撤回恢复成应用前的样子。
func TestApplyGlobalMerges(t *testing.T) {
	e := newApplyEnv(t)
	const was = "one\ntwo\nthree\nfour\nfive\n"
	e.put(e.g, "AGENTS.md", "ONE\ntwo\nthree\nfour\nfive mine\n")
	id := e.copy(modified("AGENTS.md", "one\ntwo\n3\nfour\nfive theirs\n", was))

	p := e.preview(id, global)
	assert.Equal(t, [][2]string{{"three\n", "3\n"}, {"five mine\n", "five theirs\n"}}, changes(p))
	assert.Equal(t, []bool{false, true}, []bool{p.Changes[0].Conflict, p.Changes[1].Conflict})
	assert.Equal(t, 3, *p.Changes[0].Line)

	apply := e.apply(id, global, 0)
	assert.Equal(t, "ONE\ntwo\n3\nfour\nfive mine\n", e.get(e.g, "AGENTS.md"))
	assert.Equal(t, "（没有）", e.get(e.p, "AGENTS.md"))

	listed := e.list(thrA).Copies[0].Applied
	require.Len(t, listed, 1)
	assert.Equal(t, apply, listed[0].ID)

	_, err := e.Undo(t.Context(), thrA, id, apply, nil)
	require.NoError(t, err)
	assert.Equal(t, "ONE\ntwo\nthree\nfour\nfive mine\n", e.get(e.g, "AGENTS.md"))
	assert.Empty(t, e.list(thrA).Copies[0].Applied)
	_, err = e.Undo(t.Context(), thrA, id, apply, nil)
	assert.ErrorIs(t, err, ErrNotFound)
}

// 预览之后目标又变过、应用之后又有人改过：都不写，内容保持别人改的那份。
func TestApplyAndUndoRefuseWhenChanged(t *testing.T) {
	e := newApplyEnv(t)
	e.put(e.g, "rules/r.md", "a\n")
	id := e.copy(modified("rules/r.md", "b\n", "a\n"))
	stale := e.preview(id, global)
	e.put(e.g, "rules/r.md", "a\nadded\n")
	_, _, err := e.Apply(t.Context(), e.thread(thrA), id, apigen.ConfigApplyRequest{Target: global, Revision: stale.Revision, Accept: []int{0}})
	require.ErrorIs(t, err, ErrChanged)
	assert.Equal(t, "a\nadded\n", e.get(e.g, "rules/r.md"))
	assert.Empty(t, e.list(thrA).Copies[0].Applied, "没写成就不能留下撤回记录")

	apply := e.apply(id, global, 0)
	e.put(e.g, "rules/r.md", "someone else\n")
	_, err = e.Undo(t.Context(), thrA, id, apply, nil)
	require.ErrorIs(t, err, ErrChangedSince)
	assert.Equal(t, "someone else\n", e.get(e.g, "rules/r.md"))
	require.Len(t, e.list(thrA).Copies[0].Applied, 1)

	// 自己改回了应用前的内容（撤回写完文件、删记录之前重启，也是这个样子）：算撤回成功
	e.put(e.g, "rules/r.md", "a\nadded\n")
	_, err = e.Undo(t.Context(), thrA, id, apply, nil)
	require.NoError(t, err)
	assert.Empty(t, e.list(thrA).Copies[0].Applied)
}

// 登记过的密钥、手写在密钥键后面的、跨行的私钥，都不能带进全局；其余改动照常能选。
func TestApplyNeverCarriesSecrets(t *testing.T) {
	const key = "-----BEGIN PRIVATE KEY-----\nMIIBVwIBADANBgkqhkiG9w0BAQEFAASCAT8wggE7AgEAAkEAq7BFUpkGp3+LQmlQ\n-----END PRIVATE KEY-----"
	for name, secret := range map[string]string{
		"登记过的": "use " + known, "手写的": `password: "` + handwritten1 + `"`, "私钥": key,
	} {
		t.Run(name, func(t *testing.T) {
			e := newApplyEnv(t)
			e.put(e.g, "AGENTS.md", "a\nb\nc\n")
			id := e.copy(modified("AGENTS.md", "A\nb\n"+secret+"\n", "a\nb\nc\n"))
			for _, target := range []apigen.ConfigApplyTarget{global, project} {
				p := e.preview(id, target)
				require.Len(t, p.Changes, 2)
				assert.True(t, p.Changes[1].Secret)
				for _, leak := range []string{known, handwritten1, "MIIBVwIBADANBg"} {
					assert.NotContains(t, text(p.Changes[1].Next), leak)
				}
				_, _, err := e.Apply(t.Context(), e.thread(thrA), id, apigen.ConfigApplyRequest{Target: target, Revision: p.Revision, Accept: []int{0, 1}})
				assert.ErrorIs(t, err, ErrHasSecret)
			}
			assert.Equal(t, "a\nb\nc\n", e.get(e.g, "AGENTS.md"))
			e.apply(id, global, 0)
			assert.Equal(t, "A\nb\nc\n", e.get(e.g, "AGENTS.md"))
		})
	}

	// 私钥的头尾没变、只换了中间：逐处看不出是密钥，合起来查得出
	e := newApplyEnv(t)
	const shell = "-----BEGIN PRIVATE KEY-----\nput it here\n-----END PRIVATE KEY-----\n"
	e.put(e.g, "rules/r.md", "x\n")
	id := e.copy(modified("rules/r.md", "x\n-----BEGIN PRIVATE KEY-----\nshort\n-----END PRIVATE KEY-----\n", "x\n"+shell))
	p := e.preview(id, global)
	if !p.Changes[0].Secret {
		_, _, err := e.Apply(t.Context(), e.thread(thrA), id, apigen.ConfigApplyRequest{Target: global, Revision: p.Revision, Accept: []int{0}})
		require.ErrorIs(t, err, ErrHasSecret)
	}
	assert.Equal(t, "x\n", e.get(e.g, "rules/r.md"))
}

// config.yml 逐键：项目里只写选中的键，不把全局的其余设置定死；项目层去不掉的只报处数。
func TestApplyConfigKeys(t *testing.T) {
	e := newApplyEnv(t)
	const was = "theme: dark\nold: 1\nmodelRoles:\n  default: a/one\n"
	e.put(e.g, "config.yml", "# 说明\n"+was)
	e.put(e.p, "config.yml", "theme: light\n")
	id := e.copy(modified("config.yml", "modelRoles: {default: b/new}\ntheme: blue\n", was))

	p := e.preview(id, project)
	assert.Equal(t, apigen.ConfigApplyKeys, p.Mode)
	assert.Equal(t, [][2]string{{"（没有）", "modelRoles:\n  default: b/new"}, {"theme: light", "theme: blue"}}, changes(p))
	assert.Equal(t, []bool{false, true}, []bool{p.Changes[0].Conflict, p.Changes[1].Conflict})
	assert.Equal(t, 1, p.Deletions)
	apply := e.apply(id, project, 0)
	assert.Equal(t, "theme: light\nmodelRoles:\n  default: b/new\n", e.get(e.p, "config.yml"))
	assert.Equal(t, "# 说明\n"+was, e.get(e.g, "config.yml"))
	_, err := e.Undo(t.Context(), thrA, id, apply, nil)
	require.NoError(t, err)
	assert.Equal(t, "theme: light\n", e.get(e.p, "config.yml"))

	assert.Equal(t, 0, e.preview(id, global).Deletions)
	e.apply(id, global, 0, 1, 2)
	assert.Equal(t, "# 说明\ntheme: blue\nmodelRoles:\n  default: b/new\n", e.get(e.g, "config.yml"))
	assert.Empty(t, e.preview(id, global).Changes, "已经是这样")

	broken := e.copy(modified("config.yml", "a: [", was))
	assert.Equal(t, applyYAML, *e.preview(broken, global).Unavailable)
}

// 项目的 AGENTS.md 与全局并存：只追加新增的内容，不重复，已经有的不再列。
func TestApplyAppendsToProjectAgents(t *testing.T) {
	e := newApplyEnv(t)
	e.put(e.g, "AGENTS.md", "keep\ndrop\n")
	e.put(e.p, "AGENTS.md", "project rule\n")
	id := e.copy(modified("AGENTS.md", "first\nkeep\nlast one\nlast two\n", "keep\ndrop\n\n\nend\n"))
	p := e.preview(id, project)
	assert.Equal(t, apigen.ConfigApplyAppend, p.Mode)
	require.Equal(t, [][2]string{{"（没有）", "first"}, {"（没有）", "last one\nlast two"}}, changes(p))
	e.apply(id, project, 1)
	assert.Equal(t, "project rule\n\nlast one\nlast two\n", e.get(e.p, "AGENTS.md"))
	assert.Equal(t, [][2]string{{"（没有）", "first"}}, changes(e.preview(id, project)))
}

// 项目里的同名技能整个顶替全局的：带上其余文件；只在 orb 里有的取留底，含密钥的不带并说明。撤回时全部删掉。
// 全局里的附带文件同样要查：含密钥或遮挡占位符的不能随技能写进项目，列出来说明会缺少它们。
func TestApplySkillLeavesGlobalSecretsBehind(t *testing.T) {
	e := newApplyEnv(t)
	e.put(e.g, "skills/x/SKILL.md", "v1\n")
	e.put(e.g, "skills/x/a-key.md", "password: "+known+"\n")
	e.put(e.g, "skills/x/b-masked.md", "token: [REDACTED:X]\n")
	e.put(e.g, "skills/x/c.png", "\x89PNG\x00\xff")
	e.put(e.g, "skills/x/d.md", "ok\n")
	id := e.copy(modified("skills/x/SKILL.md", "v2\n", "v1\n"))

	p := e.preview(id, project)
	assert.Equal(t, []string{"skills/x/c.png", "skills/x/d.md"}, p.Extras, "全局里的图片照常带上")
	assert.Equal(t, []apigen.ConfigApplySkipped{
		{Path: "skills/x/a-key.md", Reason: skippedSecrets}, {Path: "skills/x/b-masked.md", Reason: skippedSecrets},
	}, p.Skipped)
	e.apply(id, project, 0)
	files, err := e.p.List()
	require.NoError(t, err)
	var names []string
	for _, f := range files {
		names = append(names, f.Path)
	}
	assert.ElementsMatch(t, []string{"skills/x/SKILL.md", "skills/x/c.png", "skills/x/d.md"}, names)
}

func TestApplySkillBringsItsFiles(t *testing.T) {
	e := newApplyEnv(t)
	e.put(e.g, "skills/x/SKILL.md", "v1\n")
	e.put(e.g, "skills/x/run.sh", "#!/bin/sh\n")
	e.put(e.g, "skills/other/SKILL.md", "no\n")
	e.keep("orb-1", modified("skills/x/run.sh", "#!/bin/sh\necho orb\n", "#!/bin/sh\n"),
		created("skills/x/new.md", "new\n"), created("skills/x/key.md", "password: "+known+"\n"))
	id := e.copy(modified("skills/x/SKILL.md", "v2\n", "v1\n"))

	p := e.preview(id, project)
	assert.Equal(t, apigen.ConfigApplyCreate, p.Mode)
	assert.Equal(t, []string{"skills/x/new.md", "skills/x/run.sh"}, p.Extras)
	assert.Equal(t, []apigen.ConfigApplySkipped{{Path: "skills/x/key.md", Reason: skippedSecrets}}, p.Skipped)
	apply := e.apply(id, project, 0)
	assert.Equal(t, "v2\n", e.get(e.p, "skills/x/SKILL.md"))
	assert.Equal(t, "#!/bin/sh\n", e.get(e.p, "skills/x/run.sh"), "orb 里改过的那份要单独看过差异再应用")
	assert.Equal(t, "new\n", e.get(e.p, "skills/x/new.md"))
	assert.Equal(t, "v1\n", e.get(e.g, "skills/x/SKILL.md"))

	_, err := e.Undo(t.Context(), thrA, id, apply, nil)
	require.NoError(t, err)
	files, err := e.p.List()
	require.NoError(t, err)
	assert.Empty(t, files)
}

func TestApplyUnavailable(t *testing.T) {
	e := newApplyEnv(t)
	for path, why := range map[string]string{"models.yml": applyService, "mcp.json": applyService, "ssh.json": applyLayer} {
		id := e.copy(modified(path, "{\"a\": 1}\n", "{}\n"))
		for _, target := range []apigen.ConfigApplyTarget{global, project} {
			p := e.preview(id, target)
			assert.Equal(t, why, text(p.Unavailable), path)
			_, _, err := e.Apply(t.Context(), e.thread(thrA), id, apigen.ConfigApplyRequest{Target: target, Revision: p.Revision, Accept: []int{0}})
			assert.ErrorIs(t, err, ErrBadChoice)
		}
	}
	bin := e.copy(modified("skills/x/a.png", "\x89PNG\x00", "x"))
	assert.Equal(t, hiddenBinary, *e.preview(bin, global).Unavailable)

	id := e.copy(modified("rules/r.md", "b\n", "a\n"))
	_, err := e.Preview(t.Context(), e.thread(thrB), id, project)
	assert.ErrorIs(t, err, ErrNoProject)
	for _, accept := range [][]int{nil, {-1}, {1}} {
		_, _, err := e.Apply(t.Context(), e.thread(thrA), id, apigen.ConfigApplyRequest{Target: global, Revision: e.preview(id, global).Revision, Accept: accept})
		assert.ErrorIs(t, err, ErrBadChoice)
	}
}

// 写文件失败时不留撤回记录，目标保持原样；撤回记录里没有明文；项目或留底删掉后记录一并删掉。
func TestApplyRecords(t *testing.T) {
	e := newApplyEnv(t)
	const before = "a sentence only the owner wrote\n"
	e.put(e.g, "rules/r.md", before)
	id := e.copy(modified("rules/r.md", "b\n", before))
	count := func() (n int) {
		require.NoError(t, e.st.DB.QueryRow(`SELECT count(*) FROM config_applies`).Scan(&n))
		return n
	}

	// 与配置根同级的暂存目录建不出来：写不成
	require.NoError(t, os.Chmod(e.dir, 0o500))
	t.Cleanup(func() { _ = os.Chmod(e.dir, 0o700) })
	_, _, err := e.Apply(t.Context(), e.thread(thrA), id, apigen.ConfigApplyRequest{Target: global, Revision: e.preview(id, global).Revision, Accept: []int{0}})
	require.NoError(t, os.Chmod(e.dir, 0o700))
	if os.Geteuid() != 0 {
		require.Error(t, err)
		assert.Equal(t, before, e.get(e.g, "rules/r.md"))
		assert.Zero(t, count())
	}

	e.apply(id, project, 0)
	apply := e.apply(id, global, 0)
	_, err = e.st.DB.ExecContext(context.Background(), `PRAGMA wal_checkpoint(TRUNCATE)`)
	require.NoError(t, err)
	raw, err := os.ReadFile(filepath.Join(e.dir, "oryn.db"))
	require.NoError(t, err)
	assert.NotContains(t, string(raw), before[:20])

	require.Equal(t, 2, count())
	e.exec(`DELETE FROM projects WHERE id = ?`, prj)
	assert.Equal(t, 1, count())
	_, err = e.Undo(t.Context(), thrB, id, apply, nil)
	require.NoError(t, err, "同一台 orb 的另一个线程也能撤回")
	assert.Equal(t, before, e.get(e.g, "rules/r.md"))
	e.apply(id, global, 0)
	require.NoError(t, e.Delete(t.Context(), thrA, id))
	assert.Zero(t, count())
}

// 应用之后别处又改过：整个撤回不动，差异里标出来由主人选；没选的保持现在的内容。
func TestUndoAfterLaterEdits(t *testing.T) {
	e := newApplyEnv(t)
	e.put(e.g, "AGENTS.md", "a\nb\nc\nd\ne\n")
	id := e.copy(modified("AGENTS.md", "A\nb\nC\nd\ne\n", "a\nb\nc\nd\ne\n"))
	apply := e.apply(id, global, 0, 1)
	e.put(e.g, "AGENTS.md", "A\nb\nC later\nd\ne later\n")
	_, err := e.Undo(t.Context(), thrA, id, apply, nil)
	require.ErrorIs(t, err, ErrChangedSince)

	p, err := e.PreviewUndo(t.Context(), thrA, id, apply)
	require.NoError(t, err)
	assert.Equal(t, [][2]string{{"A\n", "a\n"}, {"C later\n", "c\n"}}, changes(p), "应用没碰过的那行不列")
	assert.Equal(t, []bool{false, true}, []bool{p.Changes[0].Conflict, p.Changes[1].Conflict})

	stale := p.Revision
	e.put(e.g, "AGENTS.md", "A\nb\nC later\nd\ne later 2\n")
	_, err = e.Undo(t.Context(), thrA, id, apply, &apigen.ConfigUndoRequest{Revision: stale, Accept: []int{0}})
	require.ErrorIs(t, err, ErrChanged)
	p, err = e.PreviewUndo(t.Context(), thrA, id, apply)
	require.NoError(t, err)
	_, err = e.Undo(t.Context(), thrA, id, apply, &apigen.ConfigUndoRequest{Revision: p.Revision, Accept: []int{0}})
	require.NoError(t, err)
	assert.Equal(t, "a\nb\nC later\nd\ne later 2\n", e.get(e.g, "AGENTS.md"))
	assert.Empty(t, e.list(thrA).Copies[0].Applied)

	// config.yml 逐键；项目里的删除也做得到
	const was = "theme: dark\n"
	e.put(e.g, "config.yml", was)
	id = e.copy(modified("config.yml", "theme: blue\nadvisor: true\n", was))
	apply = e.apply(id, project, 0, 1)
	e.put(e.p, "config.yml", "theme: green\nadvisor: true\nmine: 1\n")
	p, err = e.PreviewUndo(t.Context(), thrA, id, apply)
	require.NoError(t, err)
	// 应用前项目里没有这个文件：整份删掉要主人点头
	assert.Equal(t, apigen.ConfigApplyDelete, p.Mode)
	assert.True(t, p.Changes[0].Conflict)

	e.put(e.p, "config.yml", "keep: 1\n")
	apply = e.apply(id, project, 0, 1)
	e.put(e.p, "config.yml", "keep: 1\ntheme: green\nadvisor: true\nmine: 1\n")
	p, err = e.PreviewUndo(t.Context(), thrA, id, apply)
	require.NoError(t, err)
	assert.Equal(t, [][2]string{{"theme: green", "（没有）"}, {"advisor: true", "（没有）"}}, changes(p))
	assert.Equal(t, []bool{true, false}, []bool{p.Changes[0].Conflict, p.Changes[1].Conflict})
	_, err = e.Undo(t.Context(), thrA, id, apply, &apigen.ConfigUndoRequest{Revision: p.Revision, Accept: []int{1}})
	require.NoError(t, err)
	assert.Equal(t, "keep: 1\ntheme: green\nmine: 1\n", e.get(e.p, "config.yml"))
}

// 应用时带进去的文件之后又改过：留着并说明，其余照常删；文件已经被删掉时，放回来要主人点头。
func TestUndoSkillAfterLaterEdits(t *testing.T) {
	e := newApplyEnv(t)
	e.put(e.g, "skills/x/SKILL.md", "v1\n")
	e.put(e.g, "skills/x/a.md", "a\n")
	e.put(e.g, "skills/x/b.md", "b\n")
	id := e.copy(modified("skills/x/SKILL.md", "v2\n", "v1\n"))
	apply := e.apply(id, project, 0)
	e.put(e.p, "skills/x/b.md", "b later\n")
	_, err := e.Undo(t.Context(), thrA, id, apply, nil)
	require.ErrorIs(t, err, ErrChangedSince)
	p, err := e.PreviewUndo(t.Context(), thrA, id, apply)
	require.NoError(t, err)
	assert.Equal(t, []string{"skills/x/a.md"}, p.Extras)
	assert.Equal(t, []apigen.ConfigApplySkipped{{Path: "skills/x/b.md", Reason: skippedChanged}}, p.Skipped)
	_, err = e.Undo(t.Context(), thrA, id, apply, &apigen.ConfigUndoRequest{Revision: p.Revision, Accept: []int{0}})
	require.NoError(t, err)
	assert.Equal(t, []string{"（没有）", "（没有）", "b later\n"},
		[]string{e.get(e.p, "skills/x/SKILL.md"), e.get(e.p, "skills/x/a.md"), e.get(e.p, "skills/x/b.md")})

	apply = e.apply(id, global, 0)
	require.NoError(t, e.g.Delete("skills/x/SKILL.md"))
	_, err = e.Undo(t.Context(), thrA, id, apply, nil)
	require.ErrorIs(t, err, ErrChangedSince)
	p, err = e.PreviewUndo(t.Context(), thrA, id, apply)
	require.NoError(t, err)
	assert.Equal(t, [][2]string{{"（没有）", "v1\n"}}, changes(p))
	assert.True(t, p.Changes[0].Conflict)
}

// 从遮过的页面抄回 orb 的占位符不能写进设置，会把真的值盖掉。
func TestApplyRefusesMaskedPlaceholders(t *testing.T) {
	e := newApplyEnv(t)
	for _, text := range []string{"key [REDACTED]\n", "key [REDACTED:model/a]\n"} {
		e.put(e.g, "rules/r.md", "key real\n")
		id := e.copy(modified("rules/r.md", text, "key real\n"))
		p := e.preview(id, global)
		assert.True(t, p.Changes[0].Secret)
		_, _, err := e.Apply(t.Context(), e.thread(thrA), id, apigen.ConfigApplyRequest{Target: global, Revision: p.Revision, Accept: []int{0}})
		require.ErrorIs(t, err, ErrHasSecret)
		assert.Equal(t, "key real\n", e.get(e.g, "rules/r.md"))
	}
}
