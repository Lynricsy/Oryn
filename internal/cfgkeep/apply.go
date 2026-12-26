package cfgkeep

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"path"
	"slices"
	"strings"

	"github.com/Lynricsy/Oryn/internal/agentcfg"
	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/ids"
	"github.com/Lynricsy/Oryn/internal/store/db"
	"github.com/Lynricsy/Oryn/internal/textdiff"
)

// 应用到全局或项目：只在主人点选时写，写之前先预览。留底里「当时换成的版本」就是中央当时的原文（models.yml 与 mcp.json 下发时
// 会改写，但它们不能应用），所以拿它当共同祖先：中央之后又改过的地方看得出来，不会被整份旧文件盖掉。

const (
	configFile = "config.yml"
	agentsFile = "AGENTS.md"
)

// 整份不能应用的原因（ConfigApplyPreview.unavailable），另有 hiddenBinary 与 hiddenTooLarge。
const (
	applyService   = "service_config"
	applyLayer     = "not_supported"
	applyYAML      = "invalid_yaml"
	skippedSecrets = "secret"
	skippedChanged = "changed"
)

var (
	// ErrNoProject 表示线程不属于任何项目，不能应用到项目。
	ErrNoProject = errors.New("cfgkeep: thread has no project")
	// ErrChanged 表示预览之后目标又变过，没有写入。
	ErrChanged = errors.New("cfgkeep: target changed since the preview")
	// ErrChangedSince 表示应用之后文件又被改过，没有撤回。
	ErrChangedSince = errors.New("cfgkeep: file changed after it was applied")
	// ErrHasSecret 表示选中的改动含密钥或疑似密钥。
	ErrHasSecret = errors.New("cfgkeep: change contains a secret")
	// ErrBadChoice 表示选择与预览对不上，或这份留底不能应用。
	ErrBadChoice = errors.New("cfgkeep: invalid selection")
)

// plan 是一次应用或撤回的全部依据；预览与写入各算一遍，revision 相同才写。
type plan struct {
	home      *agentcfg.Home
	projectID string
	path      string
	cur       []byte
	curSHA    string // 空 = 目标里没有这个文件
	mode      fs.FileMode
	out       apigen.ConfigApplyPreview
	// extras 是应用时一起放进去的文件；撤回时要删掉的在 gone（路径 → 现在的哈希）。
	extras []agentcfg.BatchFile
	gone   map[string]string
	undo   bool
	// build 给出采用 accept 之后的内容；nil 表示删掉文件。
	build func(accept map[int]bool) ([]byte, error)
	m     *masker
}

// Preview 列出应用到 target 会改哪些地方。
func (s *Service) Preview(ctx context.Context, th db.Thread, id string, target apigen.ConfigApplyTarget) (apigen.ConfigApplyPreview, error) {
	p, err := s.plan(ctx, th, id, target)
	if err != nil {
		return apigen.ConfigApplyPreview{}, err
	}
	return p.out, nil
}

// Apply 写入选中的改动，返回撤回用的记录与写进了哪个项目（空 = 全局）。
func (s *Service) Apply(ctx context.Context, th db.Thread, id string, req apigen.ConfigApplyRequest) (apigen.ConfigApplied, string, error) {
	var done apigen.ConfigApplied
	p, err := s.plan(ctx, th, id, req.Target)
	if err != nil {
		return done, "", err
	}
	content, err := p.choose(req.Revision, req.Accept)
	if err != nil {
		return done, "", err
	}
	// 跨行的密钥（PEM 等）逐处看不出来，合起来再查一遍
	_, before := p.m.mask(string(p.cur))
	if _, after := p.m.mask(string(content)); after > before {
		return done, "", ErrHasSecret
	}
	files := append([]agentcfg.BatchFile{{Path: p.path, Content: content, Mode: p.mode}}, p.extras...)
	batch := agentcfg.Batch{Files: files, Expect: map[string]string{p.path: p.curSHA}}
	undo := []undoFile{{Path: p.path, Mode: p.mode, After: sha(content), Content: content}}
	if p.curSHA != "" {
		undo[0].Before = &p.cur
	}
	for _, f := range p.extras {
		batch.Expect[f.Path] = ""
		undo = append(undo, undoFile{Path: f.Path, After: sha(f.Content)})
	}
	raw, err := json.Marshal(undo)
	if err != nil {
		return done, "", err
	}
	done = apigen.ConfigApplied{ID: ids.New("cfa"), Target: req.Target, CreatedAt: s.now().UnixMilli()}
	enc, err := s.cfg.Box.Seal(undoAAD(done.ID), raw)
	if err != nil {
		return done, "", err
	}
	row := db.InsertConfigApplyParams{ID: done.ID, CopyID: id, UndoEnc: enc, CreatedAt: done.CreatedAt}
	if p.projectID != "" {
		row.ProjectID = &p.projectID
	}
	// 先有撤回记录再写文件：反过来时，中途重启会留下撤不回去的改动
	if err := s.st.Q.InsertConfigApply(ctx, row); err != nil {
		return done, "", err
	}
	if _, err := p.home.Apply(ctx, batch, nil); err != nil {
		if derr := s.st.Q.DeleteConfigApply(context.WithoutCancel(ctx), done.ID); derr != nil {
			slog.Warn("cfgkeep: 没写成的应用记录删不掉", "apply", done.ID, "err", derr)
		}
		if errors.Is(err, agentcfg.ErrModified) {
			err = ErrChanged
		}
		return done, "", err
	}
	return done, p.projectID, nil
}

// choose 核对预览之后没有变化、选择有效，返回采用之后的内容。
func (p *plan) choose(revision string, list []int) ([]byte, error) {
	if p.out.Revision != revision {
		return nil, ErrChanged
	}
	accept := map[int]bool{}
	for _, i := range list {
		if i < 0 || i >= len(p.out.Changes) {
			return nil, ErrBadChoice
		}
		if p.out.Changes[i].Secret {
			return nil, ErrHasSecret
		}
		accept[i] = true
	}
	if len(accept) == 0 {
		return nil, ErrBadChoice
	}
	return p.build(accept)
}

func undoAAD(id string) string { return "config_apply/" + id + "/undo" }

// undoFile 是应用写过的一个文件，第一个是留底对应的那个：Before 为 nil 表示应用时新建的；Content 是应用后的内容，只有第一个带着，
// 之后别处又改过时拿它当共同祖先。
type undoFile struct {
	Path    string      `json:"path"`
	Before  *[]byte     `json:"before,omitempty"`
	Mode    fs.FileMode `json:"mode,omitempty"`
	After   string      `json:"after"`
	Content []byte      `json:"content,omitempty"`
}

// PreviewUndo 列出撤回会改哪些地方。
func (s *Service) PreviewUndo(ctx context.Context, threadID, copyID, applyID string) (apigen.ConfigApplyPreview, error) {
	p, _, err := s.undoPlan(ctx, threadID, copyID, applyID)
	if err != nil {
		return apigen.ConfigApplyPreview{}, err
	}
	return p.out, nil
}

// Undo 撤回一次应用，返回改动的是哪个项目（空 = 全局）。req 为 nil 时整个撤回，应用之后又有人改过则不动、返回 ErrChangedSince；
// 否则只恢复选中的几处。
func (s *Service) Undo(ctx context.Context, threadID, copyID, applyID string, req *apigen.ConfigUndoRequest) (string, error) {
	p, file, err := s.undoPlan(ctx, threadID, copyID, applyID)
	if err != nil {
		return "", err
	}
	batch := agentcfg.Batch{Expect: p.gone}
	var content []byte
	switch {
	case req != nil:
		if content, err = p.choose(req.Revision, req.Accept); err != nil {
			return "", err
		}
	case p.curSHA == file.After && len(p.out.Skipped) == 0:
		if file.Before != nil {
			content = *file.Before
		}
	case p.out.Unavailable == nil && len(p.out.Changes)+len(p.gone)+len(p.out.Skipped) == 0:
		// 已经是应用前的样子：主人自己改回去了，或上次撤回写完文件、删记录之前重启了
		return p.projectID, s.st.Q.DeleteConfigApply(ctx, applyID)
	default:
		return "", ErrChangedSince
	}
	batch.Expect[p.path] = p.curSHA
	for rel := range p.gone {
		if rel != p.path {
			batch.Delete = append(batch.Delete, rel)
		}
	}
	if content == nil {
		batch.Delete = append(batch.Delete, p.path)
	} else {
		batch.Files = []agentcfg.BatchFile{{Path: p.path, Content: content, Mode: p.mode}}
	}
	if _, err := p.home.Apply(ctx, batch, nil); errors.Is(err, agentcfg.ErrModified) {
		if req == nil {
			return "", ErrChangedSince
		}
		return "", ErrChanged
	} else if err != nil {
		return "", err
	}
	return p.projectID, s.st.Q.DeleteConfigApply(context.WithoutCancel(ctx), applyID)
}

func (s *Service) undoPlan(ctx context.Context, threadID, copyID, applyID string) (*plan, undoFile, error) {
	row, err := s.st.Reader().GetThreadConfigApply(ctx, db.GetThreadConfigApplyParams{ThreadID: threadID, CopyID: copyID, ID: applyID})
	if errors.Is(err, sql.ErrNoRows) {
		return nil, undoFile{}, ErrNotFound
	}
	if err != nil {
		return nil, undoFile{}, err
	}
	raw, err := s.cfg.Box.Open(undoAAD(applyID), row.UndoEnc)
	if err != nil {
		return nil, undoFile{}, fmt.Errorf("%w: %w", ErrCopyUnreadable, err)
	}
	var files []undoFile
	if err := json.Unmarshal(raw, &files); err != nil {
		return nil, undoFile{}, err
	}
	f := files[0]
	p, err := s.newPlan(ctx, row.ProjectID)
	if err != nil {
		return nil, f, err
	}
	p.undo, p.path, p.gone = true, f.Path, map[string]string{}
	h := sha256.New()
	fmt.Fprintf(h, "undo\x00%s", applyID)
	for _, x := range files[1:] {
		_, now, err := read(p.home, x.Path)
		if err != nil {
			return nil, f, err
		}
		fmt.Fprintf(h, "\x00%s", now.SHA256)
		switch now.SHA256 {
		case "":
		case x.After:
			p.gone[x.Path] = now.SHA256
			p.out.Extras = append(p.out.Extras, x.Path)
		default:
			p.out.Skipped = append(p.out.Skipped, apigen.ConfigApplySkipped{Path: x.Path, Reason: skippedChanged})
		}
	}
	cur, now, err := read(p.home, f.Path)
	if err != nil {
		return nil, f, err
	}
	fmt.Fprintf(h, "\x00%s", now.SHA256)
	p.cur, p.curSHA, p.out.Revision = cur, now.SHA256, hex.EncodeToString(h.Sum(nil))
	// 权限只在重新建出这个文件时才用得上应用前的
	if p.mode = now.Mode; p.curSHA == "" {
		p.mode = f.Mode
	}
	var before []byte
	if f.Before != nil {
		before = *f.Before
	}
	if why := hidden(cur); why != "" {
		p.refuse(why)
		return p, f, nil
	}
	if p.m, err = s.masker(ctx); err != nil {
		return nil, f, err
	}
	switch {
	case f.Before == nil && p.curSHA == "", f.Before != nil && p.curSHA == sha(before):
	case f.Before == nil:
		p.out.Mode = apigen.ConfigApplyDelete
		p.add(0, string(cur), "", p.curSHA != f.After)
		p.build = func(map[int]bool) ([]byte, error) { return nil, nil }
	case p.curSHA == "":
		p.out.Mode = apigen.ConfigApplyCreate
		p.add(0, "", string(before), true)
		p.build = func(map[int]bool) ([]byte, error) { return before, nil }
	case f.Path == configFile:
		if err := p.byKey(f.Content, before); errors.Is(err, agentcfg.ErrNotMapping) {
			p.refuse(applyYAML)
		} else if err != nil {
			return nil, f, err
		}
	default:
		p.byLine(string(f.Content), string(before), false)
	}
	return p, f, nil
}

func (s *Service) applied(ctx context.Context, threadID string) (map[string][]apigen.ConfigApplied, error) {
	rows, err := s.st.Reader().ListThreadConfigApplies(ctx, threadID)
	if err != nil {
		return nil, err
	}
	out := map[string][]apigen.ConfigApplied{}
	for _, r := range rows {
		a := apigen.ConfigApplied{ID: r.ID, Target: apigen.ConfigApplyGlobal, CreatedAt: r.CreatedAt}
		if r.ProjectID != nil {
			a.Target, a.ProjectName = apigen.ConfigApplyProject, r.ProjectName
		}
		out[r.CopyID] = append(out[r.CopyID], a)
	}
	return out, nil
}

// newPlan 选定目标层，并查出会影响到的范围。
func (s *Service) newPlan(ctx context.Context, projectID *string) (*plan, error) {
	p := &plan{home: s.cfg.Global, out: apigen.ConfigApplyPreview{
		Changes: []apigen.ConfigApplyChange{}, Extras: []string{}, Skipped: []apigen.ConfigApplySkipped{}, Mode: apigen.ConfigApplyLines,
		Reach: apigen.ConfigApplyReach{Projects: []string{}},
	}}
	projects, err := s.st.Reader().ListProjects(ctx, nil)
	if err != nil {
		return nil, err
	}
	if projectID != nil {
		p.projectID = *projectID
		if p.home, err = s.cfg.Projects.For(p.projectID); err != nil {
			return nil, err
		}
	}
	for _, prj := range projects {
		if p.projectID == "" || prj.ID == p.projectID {
			p.out.Reach.Projects = append(p.out.Reach.Projects, prj.Name)
		}
	}
	p.out.Reach.Running, p.out.Reach.Later, err = s.cfg.Reach(ctx, p.projectID)
	return p, err
}

// refuse 记下整份不能应用（撤回）的原因。
func (p *plan) refuse(why string) {
	p.out.Unavailable = &why
	p.build = func(map[int]bool) ([]byte, error) { return nil, ErrBadChoice }
}

func (s *Service) plan(ctx context.Context, th db.Thread, id string, target apigen.ConfigApplyTarget) (*plan, error) {
	if !target.Valid() {
		return nil, ErrBadChoice
	}
	var projectID *string
	if target == apigen.ConfigApplyProject {
		if projectID = th.ProjectID; projectID == nil {
			return nil, ErrNoProject
		}
	}
	p, err := s.newPlan(ctx, projectID)
	if err != nil {
		return nil, err
	}
	row, content, used, err := s.open(ctx, th.ID, id)
	if err != nil {
		return nil, err
	}
	p.path = row.Path
	refuse := func(why string) (*plan, error) {
		p.refuse(why)
		return p, nil
	}
	if agentcfg.Enforced(p.path) {
		return refuse(applyService)
	}
	cur, fi, err := read(p.home, p.path)
	if errors.Is(err, agentcfg.ErrExcludedPath) || p.path == "ssh.json" {
		return refuse(applyLayer)
	}
	if err != nil {
		return nil, err
	}
	p.cur, p.curSHA, p.mode = cur, fi.SHA256, fi.Mode
	if p.curSHA == "" {
		p.mode = newMode(content)
	}
	if why := hidden(content, used, cur); why != "" {
		return refuse(why)
	}
	if p.m, err = s.masker(ctx); err != nil {
		return nil, err
	}
	switch {
	case p.path == configFile:
		if used == nil && target == apigen.ConfigApplyGlobal {
			used = cur
		}
		if err := p.byKey(used, content); errors.Is(err, agentcfg.ErrNotMapping) {
			return refuse(applyYAML)
		} else if err != nil {
			return nil, err
		}
	case p.path == agentsFile && p.projectID != "":
		p.byAppend(string(used), string(content))
	case p.curSHA == "":
		p.out.Mode = apigen.ConfigApplyCreate
		p.add(0, "", string(content), false)
		p.build = func(map[int]bool) ([]byte, error) { return content, nil }
	default:
		base := cur
		if used != nil && p.projectID == "" {
			base = used
		}
		p.byLine(string(base), string(content), used == nil || p.projectID != "")
	}
	if err := s.addExtras(ctx, p, th.ID); err != nil {
		return nil, err
	}
	h := sha256.New()
	// used 也算：之后再留一次同样的底会更新它，改动的划分与下标随之变化
	fmt.Fprintf(h, "%s\x00%s\x00%s\x00%s", id, p.projectID, p.curSHA, sha(used))
	for _, f := range p.extras {
		fmt.Fprintf(h, "\x00%s\x00%s", f.Path, sha(f.Content))
	}
	p.out.Revision = hex.EncodeToString(h.Sum(nil))
	return p, nil
}

// add 记下一处可选的改动；line 为 0 时不带行号，cur / next 为空串表示那一边没有。含密钥的不能带到别处；留底里本来就是遮挡占位符的
// 同样不能，写进设置就把真的值盖掉了。撤回是放回原处，不受此限。
func (p *plan) add(line int, cur, next string, conflict bool) {
	c := apigen.ConfigApplyChange{Conflict: conflict}
	if line > 0 {
		c.Line = &line
	}
	if cur != "" {
		text, _ := p.m.mask(cur)
		c.Current = &text
	}
	if next != "" {
		text, n := p.m.mask(next)
		c.Next, c.Secret = &text, !p.undo && (n > 0 || strings.Contains(next, "[REDACTED"))
	}
	p.out.Changes = append(p.out.Changes, c)
}

// byLine 逐处换行；blind 表示没有共同祖先，凡是换掉目标里已有内容的都要主人看过再选。
func (p *plan) byLine(base, mine string, blind bool) {
	parts := textdiff.Merge3(textdiff.Lines(base), textdiff.Lines(string(p.cur)), textdiff.Lines(mine))
	line := 1
	for _, t := range parts {
		if t.Change {
			p.add(line, joined(t.Cur), joined(t.Mine), t.Conflict || blind && len(t.Cur) > 0)
		}
		line += len(t.Cur)
	}
	p.build = func(accept map[int]bool) ([]byte, error) {
		var out []string
		i := 0
		for _, t := range parts {
			use := t.Cur
			if t.Change {
				if accept[i] {
					use = t.Mine
				}
				i++
			}
			out = append(out, use...)
		}
		return []byte(joined(out)), nil
	}
}

// joined 拼回文本，每行以换行结尾；空行也算一行，所以没有行与一个空行分得开。
func joined(lines []string) string {
	if len(lines) == 0 {
		return ""
	}
	return strings.Join(lines, "\n") + "\n"
}

// byKey 逐键应用 config.yml。项目层逐键盖在全局之上，所以只写选中的键：整份抄过去会把全局的其余设置都定死在项目里。
func (p *plan) byKey(used, mine []byte) error {
	p.out.Mode = apigen.ConfigApplyKeys
	all, err := agentcfg.KeyChanges(used, p.cur, mine)
	if err != nil {
		return err
	}
	overlay := p.projectID != "" && !p.undo
	if overlay {
		// 与当时的版本比：项目里没有这个键时，上面的比较看不到「orb 里删掉了」
		orb, err := agentcfg.KeyChanges(used, used, mine)
		if err != nil {
			return err
		}
		for _, c := range orb {
			if c.Mine == "" {
				p.out.Deletions++
			}
		}
	}
	var list []agentcfg.KeyChange
	for _, c := range all {
		if overlay {
			if c.Mine == "" {
				continue
			}
			c.Conflict = c.Cur != ""
		}
		list = append(list, c)
		p.add(0, c.Cur, c.Mine, c.Conflict)
	}
	p.build = func(accept map[int]bool) ([]byte, error) {
		var chosen []agentcfg.KeyChange
		for i, c := range list {
			if accept[i] {
				chosen = append(chosen, c)
			}
		}
		return agentcfg.ApplyKeys(p.cur, chosen)
	}
	return nil
}

// byAppend 把 orb 里新增的段落追加到项目的 AGENTS.md：它与全局那份同时生效，抄整份会重复，删改全局的内容则做不到。
func (p *plan) byAppend(used, mine string) {
	p.out.Mode = apigen.ConfigApplyAppend
	base := textdiff.Lines(used)
	var added []string
	for _, t := range textdiff.Merge3(base, base, textdiff.Lines(mine)) {
		text := strings.Trim(joined(t.Mine), "\n")
		switch {
		case !t.Change:
		case strings.TrimSpace(text) == "":
			if strings.TrimSpace(joined(t.Cur)) != "" {
				p.out.Deletions++
			}
		case !strings.Contains("\n"+string(p.cur)+"\n", "\n"+text+"\n"):
			added = append(added, text)
			p.add(0, "", text, false)
		}
	}
	p.build = func(accept map[int]bool) ([]byte, error) {
		out := strings.TrimRight(string(p.cur), "\n")
		for i, text := range added {
			if !accept[i] {
				continue
			}
			if out != "" {
				out += "\n\n"
			}
			out += text
		}
		return []byte(out + "\n"), nil
	}
}

// secretive 报告附带的文件里有没有密钥、疑似密钥或遮挡用的占位符：不论来自全局还是留底，都不能随手带到别处。
func (p *plan) secretive(content []byte) bool {
	_, n := p.m.mask(string(content))
	return n > 0 || bytes.Contains(content, []byte("[REDACTED"))
}

// addExtras 带上同一个技能（扩展、工具）目录里目标还没有的文件：项目里的同名技能整个顶替全局的，只放一个文件进去会缺胳膊少腿。
// 全局有的取全局那份（orb 里改过的由主人逐个看过差异再应用），只在 orb 里有的取留底。
func (s *Service) addExtras(ctx context.Context, p *plan, threadID string) error {
	parts := strings.Split(p.path, "/")
	if len(parts) < 3 || !slices.Contains([]string{"skills", "extensions", "tools"}, parts[0]) {
		return nil
	}
	dir := path.Join(parts[:2]...) + "/"
	seen := map[string]bool{p.path: true}
	want := func(rel string) (bool, error) {
		if !strings.HasPrefix(rel, dir) || seen[rel] {
			return false, nil
		}
		seen[rel] = true
		_, fi, err := read(p.home, rel)
		return fi.SHA256 == "", err
	}
	if p.projectID != "" {
		files, err := s.cfg.Global.List()
		if err != nil {
			return err
		}
		for _, f := range files {
			ok, err := want(f.Path)
			if err != nil {
				return err
			}
			if !ok {
				continue
			}
			content, fi, err := s.cfg.Global.Get(f.Path)
			if err != nil {
				return err
			}
			if p.secretive(content) {
				p.out.Skipped = append(p.out.Skipped, apigen.ConfigApplySkipped{Path: f.Path, Reason: skippedSecrets})
				continue
			}
			p.extras = append(p.extras, agentcfg.BatchFile{Path: f.Path, Content: content, Mode: fi.Mode})
		}
	}
	rows, err := s.st.Reader().ListThreadConfigCopies(ctx, threadID)
	if err != nil {
		return err
	}
	for _, r := range rows { // 新的在前
		ok, err := want(r.Path)
		if err != nil {
			return err
		}
		if !ok {
			continue
		}
		_, content, _, err := s.open(ctx, threadID, r.ID)
		if err != nil {
			return err
		}
		why := hidden(content)
		if why == "" && p.secretive(content) {
			why = skippedSecrets
		}
		if why != "" {
			p.out.Skipped = append(p.out.Skipped, apigen.ConfigApplySkipped{Path: r.Path, Reason: why})
			continue
		}
		p.extras = append(p.extras, agentcfg.BatchFile{Path: r.Path, Content: content, Mode: newMode(content)})
	}
	slices.SortFunc(p.extras, func(a, b agentcfg.BatchFile) int { return strings.Compare(a.Path, b.Path) })
	for _, f := range p.extras {
		p.out.Extras = append(p.out.Extras, f.Path)
	}
	return nil
}

// read 读目标里的文件；不存在时 FileInfo 为零值。
func read(h *agentcfg.Home, rel string) ([]byte, agentcfg.FileInfo, error) {
	b, fi, err := h.Get(rel)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, agentcfg.FileInfo{}, nil
	}
	return b, fi, err
}

func sha(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// newMode 是新建文件的权限：脚本可执行，与在设置里上传时一样。
func newMode(content []byte) fs.FileMode {
	if bytes.HasPrefix(content, []byte("#!")) {
		return 0o755
	}
	return 0o644
}
