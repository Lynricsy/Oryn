package artifacts

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/Lynricsy/Oryn/internal/artifacts/canvas"
	"github.com/Lynricsy/Oryn/internal/ids"
	"github.com/Lynricsy/Oryn/internal/store/db"
	"github.com/Lynricsy/Oryn/internal/transcript"
)

// 能力名（页面运行时 `oryn.use`）。
var capabilityOrder = []string{"db", "files", "sample"}

// Author 是版本的作者；零值 = 用户。
type Author struct{ ThreadID, Label string }

// Turn 是写入所属的 agent 回合（M29）：ID 由 orb 扩展生成，同一回合的版本带同一个 ID；Title 是回合的用户输入，
// 入库时只取首行（见 turnTitle）。零值 = 不属于任何回合（用户写入、助手、Runner 等）。
type Turn struct{ ID, Title string }

// FileChange 是一次写入里的一个文件改动：Remove 为真时删除 Path，否则以 Data 的内容覆盖或新增。
type FileChange struct {
	Path   string
	Data   io.Reader
	Remove bool
}

// WriteParams 是 Write 的参数。
type WriteParams struct {
	ID          string
	BaseVersion int
	Author      Author
	Note        string
	Turn        Turn
	Files       []FileChange
	// Capabilities 非 nil 时替换能力声明（参与冲突检查，伪路径 #capabilities）。
	Capabilities *[]string
	// Unchecked 里的路径不参与冲突检查（服务端自己合并好的文件，如画布的 canvas.json）。
	Unchecked []string
	// officeCommit 非 nil 表示 WOPI 提交路径（编辑器保存、清扫落草稿）：入口文件就是这份已落进内容存储的内容
	// （不读 Files、不再 stage），并且不受编辑占用的闸门限制，也不拒绝已软删除的 artifact（占用期间被删除时
	// 草稿照样落成版本，从「最近删除」恢复后就是它）。
	officeCommit *stored
}

// CreateParams 是 Create 的参数。Origin 为空按 agent。
type CreateParams struct {
	Title, Type, ProjectID, ThreadID, Origin string
	Author                                   Author
	Note                                     string
	Turn                                     Turn
	Files                                    []FileChange
	Capabilities                             []string
}

const capsPath = "#capabilities"

// entry 是清单里的一个文件。
type entry struct {
	sha  string
	size int64
}

// manifest 是一个版本的完整文件清单。
type manifest map[string]entry

func (m manifest) paths() []string {
	out := make([]string, 0, len(m))
	for p := range m {
		out = append(out, p)
	}
	slices.Sort(out)
	return out
}

// staged 是一次写入里已经落进内容存储的新文件；data 只对需要检查内容的文件保留。
// unpins 撤销这些文件的钉住（putPinned）：引用行提交之前内容清理靠钉住跳过它们，提交或放弃写入后调用 release。
type staged struct {
	writes  map[string]stored
	removes []string
	unpins  []func()
}

// release 撤销本次写入钉住的全部内容；可重复调用。
func (st *staged) release() {
	for _, u := range st.unpins {
		u()
	}
	st.unpins = nil
}

// keepBytes 报告写入时是否要在内存里保留该文件的字节（HTML 的 UTF-8 校验、canvas.json 与类型化入口文件的解析）。
// 类型化 artifact 的图片只校验文件头，不整体留在内存里；二进制（Office）类型的入口在内容存储的文件上校验。
func keepBytes(path, typ string) bool {
	return IsHTML(path) || path == EntryCanvas || (typ != "" && !IsBinaryType(typ) && path == TypeEntry(typ))
}

// fileLimit 返回单个文件的上限：二进制类型的入口用 MaxOfficeFileBytes，其余 MaxFileBytes。
func fileLimit(path, typ string) int64 {
	if IsBinaryType(typ) && path == TypeEntry(typ) {
		return MaxOfficeFileBytes
	}
	return MaxFileBytes
}

// stage 校验路径并把新文件落进内容存储（事务之外，流式）。读来源（请求体、orb 上的文件）时不持内容锁，
// 落下的内容被钉住；调用方在引用行提交之后调用返回值的 release。出错时已钉住的内容在这里撤销。
func (s *Service) stage(changes []FileChange, typ string) (staged, error) {
	out := staged{writes: map[string]stored{}}
	ok := false
	defer func() {
		if !ok {
			out.release()
		}
	}()
	seen := map[string]bool{}
	for _, ch := range changes {
		if p := PathProblem(ch.Path); p != "" {
			return staged{}, opErr(CodeInvalid, "文件路径 %q 不合法：%s。", ch.Path, p)
		}
		if seen[ch.Path] {
			return staged{}, opErr(CodeInvalid, "同一次写入里路径 %s 出现了两次。", ch.Path)
		}
		seen[ch.Path] = true
		if ch.Remove {
			out.removes = append(out.removes, ch.Path)
			continue
		}
		if ch.Data == nil {
			return staged{}, opErr(CodeInvalid, "文件 %s 缺少内容。", ch.Path)
		}
		limit := fileLimit(ch.Path, typ)
		st, unpin, err := s.putPinned(ch.Data, limit, keepBytes(ch.Path, typ))
		if errors.Is(err, errFileTooLarge) {
			return staged{}, opErr(CodeTooLarge, "文件 %s 超过单文件上限 %d MiB。请拆小或压缩。", ch.Path, limit>>20)
		}
		if err != nil {
			return staged{}, err
		}
		out.unpins = append(out.unpins, unpin)
		if IsHTML(ch.Path) && !utf8.Valid(st.data) {
			return staged{}, opErr(CodeInvalid, "文件 %s 不是合法的 UTF-8。HTML 文件必须用 UTF-8 编码。", ch.Path)
		}
		out.writes[ch.Path] = st
	}
	ok = true
	return out, nil
}

// apply 返回 base 应用 st 之后的清单。删除不存在的文件是错误。
func (st staged) apply(base manifest) (manifest, error) {
	m := make(manifest, len(base)+len(st.writes))
	for p, e := range base {
		m[p] = e
	}
	for _, p := range st.removes {
		if _, ok := m[p]; !ok {
			return nil, opErr(CodeInvalid, "要删除的文件 %s 在最新版本里不存在。", p)
		}
		delete(m, p)
	}
	for p, w := range st.writes {
		m[p] = entry{sha: w.sha, size: w.size}
	}
	return m, nil
}

// changedPaths 返回本次要写或删的路径。
func (st staged) changedPaths() []string {
	out := append([]string(nil), st.removes...)
	for p := range st.writes {
		out = append(out, p)
	}
	slices.Sort(out)
	return out
}

// NormalizeCapabilities 校验能力声明，去重并按固定顺序排列。
func NormalizeCapabilities(caps []string) ([]string, error) {
	set := map[string]bool{}
	for _, c := range caps {
		if !slices.Contains(capabilityOrder, c) {
			return nil, opErr(CodeInvalid, "未知的能力 %q；只能是 db、files、sample。", c)
		}
		set[c] = true
	}
	out := []string{}
	for _, c := range capabilityOrder {
		if set[c] {
			out = append(out, c)
		}
	}
	return out, nil
}

func capsJSON(caps []string) string {
	if caps == nil {
		caps = []string{}
	}
	b, _ := json.Marshal(caps)
	return string(b)
}

func cleanNote(note string) (string, error) {
	note = strings.TrimSpace(note)
	if n := utf8.RuneCountInString(note); n > MaxNoteRunes {
		return "", opErr(CodeInvalid, "备注有 %d 个字符，上限是 %d。", n, MaxNoteRunes)
	}
	return note, nil
}

// turnTitle 把回合的用户输入变成版本标题：取去首尾空白后的首行，截到 MaxNoteRunes 个字符；控制面代发的自动消息
// （transcript.IsAutomatedUserText，以 `[Oryn ` 开头）不算标题，返回空串。
func turnTitle(text string) string {
	text = strings.TrimSpace(text)
	if transcript.IsAutomatedUserText(text) {
		return ""
	}
	line, _, _ := strings.Cut(text, "\n")
	line = strings.TrimSpace(line)
	if utf8.RuneCountInString(line) > MaxNoteRunes {
		line = string([]rune(line)[:MaxNoteRunes])
	}
	return line
}

// filesKey 是清单的摘要：按路径排序拼接 path\x00sha256\n 后取 sha256；类型化时前面加 type\x00format\n。
func filesKey(typ string, format int, m manifest) string {
	h := sha256.New()
	if typ != "" {
		fmt.Fprintf(h, "%s\x00%d\n", typ, format)
	}
	for _, p := range m.paths() {
		fmt.Fprintf(h, "%s\x00%s\n", p, m[p].sha)
	}
	return hex.EncodeToString(h.Sum(nil))
}

// shape 是根据清单算出的 kind、页数与格式。
type shape struct {
	kind   string
	pages  int
	format int
}

// fileBytes 返回清单里某个文件的字节：本次写入的取内存里的，其余从内容存储读。
func (s *Service) fileBytes(st staged, m manifest, path string) ([]byte, error) {
	if w, ok := st.writes[path]; ok && w.data != nil {
		return w.data, nil
	}
	e, ok := m[path]
	if !ok {
		return nil, nil
	}
	return s.c.read(e.sha)
}

// headBytes 返回清单里某个文件的前 n 个字节（文件更短时是全部）：本次写入且留在内存里的直接截取，其余从内容存储读。
func (s *Service) headBytes(st staged, m manifest, path string, n int) ([]byte, error) {
	if w, ok := st.writes[path]; ok && w.data != nil {
		return w.data[:min(n, len(w.data))], nil
	}
	f, err := s.c.open(m[path].sha)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	buf := make([]byte, n)
	k, err := io.ReadFull(f, buf)
	if err != nil && !errors.Is(err, io.ErrUnexpectedEOF) && !errors.Is(err, io.EOF) {
		return nil, err
	}
	return buf[:k], nil
}

// validateTyped 按类型规格校验类型化 artifact 的清单：入口文件给完整内容，其余文件给文件头；
// 二进制类型只允许入口一个文件，并在内容存储的文件上调 Inspect。
func (s *Service) validateTyped(typ string, m manifest, st staged) (shape, error) {
	spec, ok := LookupType(typ)
	if !ok {
		return shape{}, opErr(CodeInvalid, "未知的类型 %q；可用的类型：%s。", typ, typeNames)
	}
	if spec.Inspect != nil {
		e, ok := m[spec.Entry]
		if !ok || len(m) != 1 {
			return shape{}, opErr(CodeInvalid, "%s artifact 只能有 %s 这一个文件。", typeLabel(typ), spec.Entry)
		}
		f, err := s.c.open(e.sha)
		if err != nil {
			return shape{}, err
		}
		defer f.Close()
		pages, ps := spec.Inspect(f, e.size)
		if len(ps) > 0 {
			return shape{}, typedInvalid(typ, ps)
		}
		return shape{kind: spec.Kind, pages: pages, format: spec.Format}, nil
	}
	files := make(map[string][]byte, len(m))
	for p := range m {
		var b []byte
		var err error
		if p == spec.Entry {
			b, err = s.fileBytes(st, m, p)
		} else {
			b, err = s.headBytes(st, m, p, sniffBytes)
		}
		if err != nil {
			return shape{}, err
		}
		files[p] = b
	}
	if ps := spec.Validate(files); len(ps) > 0 {
		return shape{}, typedInvalid(typ, ps)
	}
	return shape{kind: spec.Kind, pages: spec.Pages(files[spec.Entry]), format: spec.Format}, nil
}

// validate 校验一个版本的清单并算出它的形态。
func (s *Service) validate(typ string, m manifest, st staged) (shape, error) {
	if len(m) == 0 {
		return shape{}, opErr(CodeInvalid, "artifact 至少要有一个文件。")
	}
	if len(m) > MaxVersionFiles {
		return shape{}, opErr(CodeTooLarge, "一个版本最多 %d 个文件，这次有 %d 个。", MaxVersionFiles, len(m))
	}
	var total int64
	for _, e := range m {
		total += e.size
	}
	maxTotal := int64(MaxVersionBytes)
	if IsBinaryType(typ) {
		maxTotal = MaxOfficeFileBytes
	}
	if total > maxTotal {
		return shape{}, opErr(CodeTooLarge, "一个版本的文件总共不能超过 %d MiB，这次是 %.1f MiB。", maxTotal>>20, float64(total)/(1<<20))
	}
	if p := CaseClash(m.paths()); p != "" {
		return shape{}, opErr(CodeInvalid, "路径 %s 与另一个文件只差大小写；同一版本里不能有这样的两个文件。", p)
	}
	if typ != "" {
		return s.validateTyped(typ, m, st)
	}
	_, hasHTML := m[EntryHTML]
	_, hasCanvas := m[EntryCanvas]
	if !hasHTML && !hasCanvas {
		return shape{}, opErr(CodeInvalid, "页面 artifact 必须有入口文件 index.html（画布则是 canvas.json）。")
	}
	if !hasCanvas {
		return shape{kind: KindWeb, pages: 1}, nil
	}
	b, err := s.fileBytes(st, m, EntryCanvas)
	if err != nil {
		return shape{}, err
	}
	pages, problem := canvasProblem(b, func(p string) bool { _, ok := m[p]; return ok })
	if problem != "" {
		return shape{}, opErr(CodeInvalid, "%s修正后再写；canvas.json 的格式见 read_artifact_guide 的 canvas 主题。", problem)
	}
	return shape{kind: KindCanvas, pages: pages}, nil
}

// canvasProblem 严格解析 canvas.json 并检查每个画框的文件都在版本里（has 报告文件是否存在）；
// 合法时返回画框数，否则返回问题说明（中文，带位置）。导入把它映射成 bad_canvas。
func canvasProblem(b []byte, has func(string) bool) (int, string) {
	doc, err := canvas.Parse(b)
	if err != nil {
		return 0, fmt.Sprintf("canvas.json 不合法：%v。", err)
	}
	if missing := canvas.MissingPageFiles(doc, has); len(missing) > 0 {
		return 0, fmt.Sprintf("canvas.json 的画框引用了这个版本里没有的文件：%s。把这些 HTML 文件一起写进来，或改画框的 file。", strings.Join(missing, "、"))
	}
	return len(doc.Pages), ""
}

// loadManifest 读一个版本的清单。
func loadManifest(ctx context.Context, q *db.Queries, id string, n int64) (manifest, error) {
	rows, err := q.ListArtifactFiles(ctx, db.ListArtifactFilesParams{ArtifactID: id, N: n})
	if err != nil {
		return nil, err
	}
	m := make(manifest, len(rows))
	for _, r := range rows {
		m[r.Path] = entry{sha: r.Sha256, size: r.Size}
	}
	return m, nil
}

// checkBase 是按文件粒度的乐观并发检查：base == head 直接通过；否则 paths（可含伪路径 #capabilities）里
// 任何一个在 base 与 head 两版里内容不同就冲突。
func checkBase(ctx context.Context, q *db.Queries, id string, base int, head int64, paths []string) error {
	if int64(base) == head {
		return nil
	}
	if base < 1 || int64(base) > head {
		return &OpError{Code: CodeInvalid, Message: fmt.Sprintf("baseVersion %d 不存在；artifact %s 现在是版本 %d。先 read_artifact 拿到最新版本号。", base, id, head), State: &State{Version: int(head)}}
	}
	bm, err := loadManifest(ctx, q, id, int64(base))
	if err != nil {
		return err
	}
	hm, err := loadManifest(ctx, q, id, head)
	if err != nil {
		return err
	}
	var changed []string
	for _, p := range paths {
		if p == capsPath {
			bv, err := q.GetArtifactVersion(ctx, db.GetArtifactVersionParams{ArtifactID: id, N: int64(base)})
			if err != nil {
				return err
			}
			hv, err := q.GetArtifactVersion(ctx, db.GetArtifactVersionParams{ArtifactID: id, N: head})
			if err != nil {
				return err
			}
			if bv.Capabilities != hv.Capabilities {
				changed = append(changed, p)
			}
			continue
		}
		if bm[p].sha != hm[p].sha {
			changed = append(changed, p)
		}
	}
	if len(changed) == 0 {
		return nil
	}
	slices.Sort(changed)
	return &OpError{
		Code: CodeConflict,
		Message: fmt.Sprintf("%s 现在是版本 %d，%s 在你的 baseVersion %d 之后被改过。重新 read_artifact 后在版本 %d 上再改。",
			id, head, strings.Join(changed, "、"), base, head),
		State: &State{Version: int(head), Changed: changed},
	}
}

// insertVersion 在事务里插入版本行与文件行，并更新 artifact 的 head。
func (s *Service) insertVersion(ctx context.Context, q *db.Queries, id string, n int64, typ string, m manifest, sh shape, caps []string, author Author, note string, turn Turn) error {
	var size int64
	for _, e := range m {
		size += e.size
	}
	var format *int64
	if typ != "" {
		f := int64(sh.format)
		format = &f
	}
	now := s.now().UnixMilli()
	if err := q.InsertArtifactVersion(ctx, db.InsertArtifactVersionParams{
		ArtifactID: id, N: n, Size: size, Pages: int64(sh.pages), AuthorThreadID: nullable(author.ThreadID),
		AuthorLabel: author.Label, Note: nullable(note), Capabilities: capsJSON(caps), Format: format,
		FilesKey: filesKey(typ, sh.format, m), CreatedAt: now,
		TurnID: nullable(strings.TrimSpace(turn.ID)), Title: nullable(turnTitle(turn.Title)),
	}); err != nil {
		return err
	}
	for _, p := range m.paths() {
		e := m[p]
		if err := q.InsertArtifactFile(ctx, db.InsertArtifactFileParams{ArtifactID: id, N: n, Path: p, Sha256: e.sha, Size: e.size}); err != nil {
			return err
		}
	}
	return q.UpdateArtifactHead(ctx, db.UpdateArtifactHeadParams{ID: id, Head: n, Size: size, Pages: int64(sh.pages), Kind: sh.kind, UpdatedAt: now})
}

func (s *Service) rateCheck(a Author) error {
	if a.ThreadID != "" && !s.lim.allow(a.ThreadID, s.now(), WritesPerMinute) {
		return opErr(CodeRateLimited, "这个线程一分钟内写入 artifact 超过 %d 次。等一会儿再写，或把多处改动合并成一次 update_artifact。", WritesPerMinute)
	}
	return nil
}

func (s *Service) rateRecord(a Author) {
	if a.ThreadID != "" {
		s.lim.record(a.ThreadID, s.now())
	}
}

// Create 新建 artifact（版本 1）。
func (s *Service) Create(ctx context.Context, p CreateParams) (Artifact, error) {
	return s.create(ctx, p, nil)
}

// create 新建 artifact；pre 非 nil 时文件已经落进内容存储（导入流式写入），不再读 p.Files。
func (s *Service) create(ctx context.Context, p CreateParams, pre *staged) (Artifact, error) {
	title, err := CleanTitle(p.Title)
	if err != nil {
		return Artifact{}, err
	}
	note, err := cleanNote(p.Note)
	if err != nil {
		return Artifact{}, err
	}
	if p.Origin == "" {
		p.Origin = OriginAgent
	}
	if p.Origin != OriginAgent && p.Origin != OriginImport {
		return Artifact{}, opErr(CodeInvalid, "未知的来源 %q。", p.Origin)
	}
	if p.Type != "" && TypeEntry(p.Type) == "" {
		return Artifact{}, opErr(CodeInvalid, "未知的类型 %q；可用的类型：%s。普通页面与画布不写 type。", p.Type, typeNames)
	}
	caps, err := NormalizeCapabilities(p.Capabilities)
	if err != nil {
		return Artifact{}, err
	}
	if err := s.rateCheck(p.Author); err != nil {
		return Artifact{}, err
	}
	var st staged
	if pre != nil {
		// 导入路径：内容已由调用方落下并钉住，调用方在这里返回之后撤销
		st = *pre
	} else {
		if st, err = s.stage(p.Files, p.Type); err != nil {
			return Artifact{}, err
		}
		defer st.release()
	}
	if s.afterStage != nil {
		s.afterStage()
	}
	if len(st.removes) > 0 {
		return Artifact{}, opErr(CodeInvalid, "新建 artifact 时不能删除文件。")
	}
	m, _ := st.apply(nil)
	sh, err := s.validate(p.Type, m, st)
	if err != nil {
		return Artifact{}, err
	}
	id := ids.Artifact()
	now := s.now().UnixMilli()
	err = s.st.Tx(ctx, func(q *db.Queries) error {
		if err := q.InsertArtifact(ctx, db.InsertArtifactParams{
			ID: id, ProjectID: nullable(p.ProjectID), ThreadID: nullable(p.ThreadID), Origin: p.Origin, Type: nullable(p.Type),
			Kind: sh.kind, Title: title, Head: 1, Pages: int64(sh.pages), CreatedAt: now, UpdatedAt: now,
		}); err != nil {
			return err
		}
		return s.insertVersion(ctx, q, id, 1, p.Type, m, sh, caps, p.Author, note, p.Turn)
	})
	if err != nil {
		return Artifact{}, err
	}
	s.rateRecord(p.Author)
	s.versioned(id, 1)
	s.autoPublish(ctx, id)
	return s.Get(ctx, id)
}

// Write 在 BaseVersion 上写入一个新版本：新清单 = 最新版本的清单应用 Files（同路径覆盖，Remove 删除）。
// 冲突按文件粒度检查（见 checkBase），整个写入在一个事务里，失败时不落任何版本。
func (s *Service) Write(ctx context.Context, p WriteParams) (Artifact, error) {
	note, err := cleanNote(p.Note)
	if err != nil {
		return Artifact{}, err
	}
	if len(p.Files) == 0 && p.Capabilities == nil && p.officeCommit == nil {
		return Artifact{}, opErr(CodeInvalid, "这次写入没有任何改动。")
	}
	var caps []string
	if p.Capabilities != nil {
		if caps, err = NormalizeCapabilities(*p.Capabilities); err != nil {
			return Artifact{}, err
		}
	}
	if !ValidID(p.ID) {
		return Artifact{}, notFound(p.ID)
	}
	unlock := s.locks.lock(p.ID)
	defer unlock()
	cur, err := getRow(ctx, s.st.Q, p.ID)
	if err != nil {
		return Artifact{}, err
	}
	if cur.DeletedAt != nil && p.officeCommit == nil {
		return Artifact{}, deletedErr(p.ID)
	}
	if err := s.rateCheck(p.Author); err != nil {
		return Artifact{}, err
	}
	// 先在事务外查一次占用：被占用时不必把请求体读进内容存储（事务里还会再查一次）
	if p.officeCommit == nil {
		if err := officeGate(ctx, s.st.Q, p.ID); err != nil {
			return Artifact{}, err
		}
	}
	typ := deref(cur.Type)
	var st staged
	if p.officeCommit != nil {
		// 编辑器保存：内容已由 WOPI 回调落下并钉住，回调在这里返回之后撤销
		st = staged{writes: map[string]stored{TypeEntry(typ): *p.officeCommit}}
	} else {
		if st, err = s.stage(p.Files, typ); err != nil {
			return Artifact{}, err
		}
		defer st.release()
	}
	if s.afterStage != nil {
		s.afterStage()
	}
	var n int64
	err = s.st.Tx(ctx, func(q *db.Queries) error {
		a, err := getRow(ctx, q, p.ID)
		if err != nil {
			return err
		}
		if a.DeletedAt != nil && p.officeCommit == nil {
			return deletedErr(p.ID)
		}
		if p.officeCommit == nil {
			if err := officeGate(ctx, q, p.ID); err != nil {
				return err
			}
		}
		check := slices.DeleteFunc(st.changedPaths(), func(path string) bool { return slices.Contains(p.Unchecked, path) })
		if p.Capabilities != nil {
			check = append(check, capsPath)
		}
		if err := checkBase(ctx, q, p.ID, p.BaseVersion, a.Head, check); err != nil {
			return err
		}
		headM, err := loadManifest(ctx, q, p.ID, a.Head)
		if err != nil {
			return err
		}
		m, err := st.apply(headM)
		if err != nil {
			return err
		}
		sh, err := s.validate(typ, m, st)
		if err != nil {
			return err
		}
		if p.Capabilities == nil {
			hv, err := q.GetArtifactVersion(ctx, db.GetArtifactVersionParams{ArtifactID: p.ID, N: a.Head})
			if err != nil {
				return err
			}
			caps = versionFromRow(hv).Capabilities
		}
		n = a.Head + 1
		return s.insertVersion(ctx, q, p.ID, n, typ, m, sh, caps, p.Author, note, p.Turn)
	})
	if err != nil {
		return Artifact{}, err
	}
	s.rateRecord(p.Author)
	s.versioned(p.ID, int(n))
	if s.afterCommit != nil {
		s.afterCommit()
	}
	// 写锁还在手里，读回的就是版本 n。EditElement 的调用方按返回的版本换算偏移，不能是别人后写的版本
	return s.Get(ctx, p.ID)
}

// UploadVersion 用 r 的内容替换 Office artifact 的入口文件，在 base 上写一个新版本（作者是用户）。
// 只接受二进制（Office）类型；冲突检查同 Write，文件校验不过回 bad_office（与导入一致）。
func (s *Service) UploadVersion(ctx context.Context, id string, base int, r io.Reader) (Artifact, error) {
	a, err := s.Get(ctx, id)
	if err != nil {
		return Artifact{}, err
	}
	if !IsBinaryType(a.Type) {
		return Artifact{}, opErr(CodeInvalid, "只有 Office artifact 能上传新版本；artifact %s 不是。", id)
	}
	out, err := s.Write(ctx, WriteParams{ID: id, BaseVersion: base, Files: []FileChange{{Path: TypeEntry(a.Type), Data: r}}})
	if oe, ok := AsOpError(err); ok && oe.Code == CodeInvalid {
		return Artifact{}, &OpError{Code: CodeBadOffice, Message: oe.Message}
	}
	return out, err
}

// RestoreVersion 把旧版本 version 的文件清单、能力声明与格式复制成新的最新版本。冲突检查的路径是两版之间
// 内容不同的全部路径。新版本不属于任何回合；agent 的恢复走 restoreVersion 带上回合。
func (s *Service) RestoreVersion(ctx context.Context, id string, version, base int, author Author) (Artifact, error) {
	return s.restoreVersion(ctx, id, version, base, author, Turn{})
}

// restoreVersion 是 RestoreVersion，新版本记在 turn 回合下。
func (s *Service) restoreVersion(ctx context.Context, id string, version, base int, author Author, turn Turn) (Artifact, error) {
	if !ValidID(id) {
		return Artifact{}, notFound(id)
	}
	unlock := s.locks.lock(id)
	defer unlock()
	if err := s.rateCheck(author); err != nil {
		return Artifact{}, err
	}
	var n int64
	err := s.st.Tx(ctx, func(q *db.Queries) error {
		a, err := getRow(ctx, q, id)
		if err != nil {
			return err
		}
		if a.DeletedAt != nil {
			return deletedErr(id)
		}
		if err := officeGate(ctx, q, id); err != nil {
			return err
		}
		if version < 1 || int64(version) > a.Head {
			return opErr(CodeNotFound, "artifact %s 没有版本 %d（最新是版本 %d）。", id, version, a.Head)
		}
		if int64(version) == a.Head {
			return opErr(CodeInvalid, "版本 %d 已经是最新版本，不需要恢复。", version)
		}
		old, err := loadManifest(ctx, q, id, int64(version))
		if err != nil {
			return err
		}
		headM, err := loadManifest(ctx, q, id, a.Head)
		if err != nil {
			return err
		}
		ov, err := q.GetArtifactVersion(ctx, db.GetArtifactVersionParams{ArtifactID: id, N: int64(version)})
		if err != nil {
			return err
		}
		hv, err := q.GetArtifactVersion(ctx, db.GetArtifactVersionParams{ArtifactID: id, N: a.Head})
		if err != nil {
			return err
		}
		var diff []string
		for p, e := range old {
			if headM[p].sha != e.sha {
				diff = append(diff, p)
			}
		}
		for p := range headM {
			if _, ok := old[p]; !ok {
				diff = append(diff, p)
			}
		}
		if ov.Capabilities != hv.Capabilities {
			diff = append(diff, capsPath)
		}
		if err := checkBase(ctx, q, id, base, a.Head, diff); err != nil {
			return err
		}
		v := versionFromRow(ov)
		n = a.Head + 1
		sh := shape{kind: a.Kind, pages: v.Pages, format: v.Format}
		if deref(a.Type) == "" {
			if _, ok := old[EntryCanvas]; ok {
				sh.kind = KindCanvas
			} else {
				sh.kind = KindWeb
			}
		}
		return s.insertVersion(ctx, q, id, n, deref(a.Type), old, sh, v.Capabilities, author, fmt.Sprintf("恢复自版本 %d", version), turn)
	})
	if err != nil {
		return Artifact{}, err
	}
	s.rateRecord(author)
	s.versioned(id, int(n))
	return s.Get(ctx, id)
}
