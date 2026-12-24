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

// plan 是一次应用的全部依据；预览与应用各算一遍，revision 相同才写。
type plan struct {
	home      *agentcfg.Home
	projectID string
	path      string
	cur       []byte
	curSHA    string // 空 = 目标里没有这个文件
	mode      fs.FileMode
	out       apigen.ConfigApplyPreview
	extras    []agentcfg.BatchFile
	build     func(accept map[int]bool) ([]byte, error)
	m         *masker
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
	if p.out.Revision != req.Revision {
		return done, "", ErrChanged
	}
	accept := map[int]bool{}
	for _, i := range req.Accept {
		if i < 0 || i >= len(p.out.Changes) {
			return done, "", ErrBadChoice
		}
		if p.out.Changes[i].Secret {
			return done, "", ErrHasSecret
		}
		accept[i] = true
	}
	if len(accept) == 0 {
		return done, "", ErrBadChoice
	}
	content, err := p.build(accept)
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
	undo := []undoFile{{Path: p.path, Mode: p.mode, After: sha(content)}}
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

func undoAAD(id string) string { return "config_apply/" + id + "/undo" }

// undoFile 是应用写过的一个文件：Before 为 nil 表示应用时新建的。
type undoFile struct {
	Path   string      `json:"path"`
	Before *[]byte     `json:"before,omitempty"`
	Mode   fs.FileMode `json:"mode,omitempty"`
	After  string      `json:"after"`
}

// Undo 撤回一次应用，返回改动的是哪个项目（空 = 全局）。
func (s *Service) Undo(ctx context.Context, threadID, copyID, applyID string) (string, error) {
	row, err := s.st.Reader().GetThreadConfigApply(ctx, db.GetThreadConfigApplyParams{ThreadID: threadID, CopyID: copyID, ID: applyID})
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrNotFound
	}
	if err != nil {
		return "", err
	}
	raw, err := s.cfg.Box.Open(undoAAD(applyID), row.UndoEnc)
	if err != nil {
		return "", fmt.Errorf("%w: %w", ErrCopyUnreadable, err)
	}
	var files []undoFile
	if err := json.Unmarshal(raw, &files); err != nil {
		return "", err
	}
	home, projectID := s.cfg.Global, ""
	if row.ProjectID != nil {
		projectID = *row.ProjectID
		if home, err = s.cfg.Projects.For(projectID); err != nil {
			return "", err
		}
	}
	batch := agentcfg.Batch{Expect: map[string]string{}}
	for _, f := range files {
		batch.Expect[f.Path] = f.After
		if f.Before == nil {
			batch.Delete = append(batch.Delete, f.Path)
		} else {
			batch.Files = append(batch.Files, agentcfg.BatchFile{Path: f.Path, Content: *f.Before, Mode: f.Mode})
		}
	}
	_, err = home.Apply(ctx, batch, nil)
	if errors.Is(err, agentcfg.ErrModified) {
		// 已经是应用前的样子：主人自己改回去了，或上次撤回写完文件、删记录之前重启了
		back, rerr := reverted(home, files)
		if rerr != nil {
			return "", rerr
		}
		if !back {
			return "", ErrChangedSince
		}
	} else if err != nil {
		return "", err
	}
	return projectID, s.st.Q.DeleteConfigApply(context.WithoutCancel(ctx), applyID)
}

func reverted(home *agentcfg.Home, files []undoFile) (bool, error) {
	for _, f := range files {
		_, now, err := read(home, f.Path)
		if err != nil {
			return false, err
		}
		want := ""
		if f.Before != nil {
			want = sha(*f.Before)
		}
		if now.SHA256 != want {
			return false, nil
		}
	}
	return true, nil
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

func (s *Service) plan(ctx context.Context, th db.Thread, id string, target apigen.ConfigApplyTarget) (*plan, error) {
	p := &plan{out: apigen.ConfigApplyPreview{
		Changes: []apigen.ConfigApplyChange{}, Extras: []string{}, Skipped: []apigen.ConfigApplySkipped{}, Mode: apigen.ConfigApplyLines,
	}}
	switch target {
	case apigen.ConfigApplyGlobal:
		p.home = s.cfg.Global
	case apigen.ConfigApplyProject:
		if th.ProjectID == nil {
			return nil, ErrNoProject
		}
		p.projectID = *th.ProjectID
		var err error
		if p.home, err = s.cfg.Projects.For(p.projectID); err != nil {
			return nil, err
		}
	default:
		return nil, ErrBadChoice
	}
	row, content, used, err := s.open(ctx, th.ID, id)
	if err != nil {
		return nil, err
	}
	p.path = row.Path
	refuse := func(why string) (*plan, error) {
		p.out.Unavailable = &why
		p.build = func(map[int]bool) ([]byte, error) { return nil, ErrBadChoice }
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

// add 记下一处可选的改动；line 为 0 时不带行号，cur / mine 为空串表示那一边没有。
func (p *plan) add(line int, cur, mine string, conflict bool) {
	c := apigen.ConfigApplyChange{Conflict: conflict}
	if line > 0 {
		c.Line = &line
	}
	if cur != "" {
		text, _ := p.m.mask(cur)
		c.Current = &text
	}
	if mine != "" {
		text, n := p.m.mask(mine)
		c.Orb, c.Secret = &text, n > 0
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
	if p.projectID != "" {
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
		if p.projectID != "" {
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
		if why == "" {
			if _, n := p.m.mask(string(content)); n > 0 {
				why = skippedSecrets
			}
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
