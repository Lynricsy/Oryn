// Package refs 解析与列举 agent 回复里的控制面引用 `oryn://<kind>/<id>`（M51，docs/plan-m51.md「契约 3」）。
//
// 两个入口，都以一个线程为视角：
//   - Resolve（REST `POST /threads/{id}/refs/resolve`，只给主人）：按位置一一回 apigen.ThreadRef。主人本来看得到全部
//     线程、项目、artifact、box 与事项，这几类只要存在就是 ok；对话密钥严格沿用注册给 Core 时的解析规则（线程级 → 本项目
//     → 全局，不可信线程只认在该线程里粘贴的），所以同一个 id 在不同线程里可能指向不同的行、或者 unavailable。
//     不合法、不存在与无权一律 unavailable，不区分（不泄露「存在但看不到」）。
//   - List（ctl refs.list，orb / Runner 里的 agent 经 list_refs 与 `oryn refs`）：按调用方线程的权限列出它可以写进回复的
//     对象，每类至多 MaxItems 项；密钥只给 id 与 label，永不含值。事项只有 Bot 能发现，不列。
package refs

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/artifacts"
	"github.com/Lynricsy/Oryn/internal/boxes"
	"github.com/Lynricsy/Oryn/internal/modelcat"
	"github.com/Lynricsy/Oryn/internal/orbs"
	"github.com/Lynricsy/Oryn/internal/secrets"
	"github.com/Lynricsy/Oryn/internal/store"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

// Scheme 是控制面引用的前缀。
const Scheme = "oryn://"

// 引用的 kind（契约 1「oryn:// 的 kind」）。
const (
	KindThread   = "thread"
	KindArtifact = "artifact"
	KindSecret   = "secret"
	KindProject  = "project"
	KindBox      = "box"
	KindItem     = "item"
	KindModel    = "model"
)

// 别名：thread/self 是调用方线程，project/current 是它所属的项目。
const (
	AliasSelf    = "self"
	AliasCurrent = "current"
)

// 上限（契约 3）。
const (
	// MaxItems 是 List 每一类的项数上限。
	MaxItems = 100
	// MaxResolve / MaxRefBytes 是一次 Resolve 的引用个数与单个引用的字节数上限（由 REST 处理器在调用前校验）。
	MaxResolve  = 100
	MaxRefBytes = 512
)

// ListKinds 是 List 认的 kind，也是全部列出时的顺序。
var ListKinds = []string{KindThread, KindProject, KindArtifact, KindSecret, KindBox, KindModel}

var (
	// ErrThreadNotFound 表示 Resolve 的视角线程不存在。
	ErrThreadNotFound = errors.New("refs: thread not found")
	// ErrUnknownKind 表示 List 的 kind 不是 ListKinds 之一。
	ErrUnknownKind = errors.New("refs: unknown kind")
)

// Artifacts 是 artifact 的读取（*artifacts.Service 满足）。不存在时 Get 回 artifacts.CodeNotFound 的 *artifacts.OpError。
type Artifacts interface {
	Get(ctx context.Context, id string) (artifacts.Artifact, error)
	List(ctx context.Context, f artifacts.Filter) ([]artifacts.Artifact, error)
}

// Boxes 是 box 的读取（*boxes.Service 满足）。不存在时 Get 回 boxes.CodeBoxNotFound 的 *boxes.Error。
type Boxes interface {
	Get(ctx context.Context, ref string) (apigen.Box, error)
	List(ctx context.Context) ([]apigen.Box, error)
}

// Models 是中央模型目录（*modelcat.Catalog 满足）。
type Models interface {
	Get(ctx context.Context, force bool) (modelcat.Result, error)
}

// Related 是调用方线程可以引用的另一个线程及其关系（parent / child / project / space）。
type Related struct {
	Thread   db.Thread
	Relation string
}

// Threads 给出调用方线程可以引用的别的线程：与 thread.list 同一规则（coord.Service 满足）。
type Threads interface {
	RefThreads(ctx context.Context, caller db.Thread) ([]Related, error)
}

// Config 是 Service 的依赖。Store 必填；其余为 nil 时对应的 kind 一律 unavailable、List 为空（测试与未配置的部署）。
type Config struct {
	Store     *store.Store
	Artifacts Artifacts
	Boxes     Boxes
	Models    Models
	Threads   Threads
}

// Service 解析与列举控制面引用；只读，可并发使用。
type Service struct {
	cfg Config
}

// New 构造 Service。
func New(cfg Config) *Service { return &Service{cfg: cfg} }

// Ref 是解析后的一个引用。
type Ref struct {
	Kind string
	// ID 是地址里的 id 原文（别名 self / current 不在这里展开）。
	ID string
	// Version 是 artifact 的 ?v=N；0 = 没给。
	Version int
}

var (
	// plainIDRe 是线程与项目 id 的字符集（T-<uuid>、prj_<ULID> 等；真伪由查库决定）。
	plainIDRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,127}$`)
	// itemRe 是事项编号（正整数，不带 #）。
	itemRe = regexp.MustCompile(`^[1-9][0-9]{0,17}$`)
	// versionRe 是 artifact 的 ?v=N。
	versionRe = regexp.MustCompile(`^v=([1-9][0-9]{0,8})$`)
)

// maxModelSelector 是模型 selector（provider/id）的字节上限。
const maxModelSelector = 256

// Parse 解析 `oryn://<kind>/<id>[?v=N]`。ok = false 表示不合法：不是 oryn://、kind 不认得、id 不符合该 kind 的形状，
// 或带了 artifact 之外的查询串；此时 Ref.Kind 仍是地址里的 kind 原文（供 unavailable 原样回显）。
// model 的 id 是 `<provider>/<id>`，可以再含 `/`；只有 artifact 可带 `?v=N`。不做百分号解码。
func Parse(s string) (Ref, bool) {
	rest, ok := strings.CutPrefix(s, Scheme)
	if !ok {
		return Ref{}, false
	}
	kind, path, ok := strings.Cut(rest, "/")
	r := Ref{Kind: kind}
	if !ok {
		return r, false
	}
	path, query, hasQuery := strings.Cut(path, "?")
	if hasQuery {
		m := versionRe.FindStringSubmatch(query)
		if kind != KindArtifact || m == nil {
			return r, false
		}
		r.Version, _ = strconv.Atoi(m[1])
	}
	r.ID = path
	switch kind {
	case KindThread:
		ok = path == AliasSelf || plainIDRe.MatchString(path)
	case KindProject:
		ok = path == AliasCurrent || plainIDRe.MatchString(path)
	case KindArtifact:
		ok = artifacts.ValidID(path)
	case KindSecret:
		ok = secrets.ValidChatSecretID(path)
	case KindBox:
		ok = boxes.ValidName(path)
	case KindItem:
		ok = itemRe.MatchString(path)
	case KindModel:
		ok = validModel(path)
	default:
		ok = false
	}
	return r, ok
}

// validModel 判断 selector 是否形如 provider/id：两段都非空、没有空段、不含空白与控制字符、不超过 maxModelSelector 字节。
func validModel(sel string) bool {
	if len(sel) > maxModelSelector || !strings.Contains(sel, "/") {
		return false
	}
	for seg := range strings.SplitSeq(sel, "/") {
		if seg == "" {
			return false
		}
	}
	return !strings.ContainsFunc(sel, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) || r == '#' })
}

// Resolve 以 threadID 为视角解析 refs，结果与 refs 按位置一一对应（Ref 为请求原文）。线程不存在 → ErrThreadNotFound；
// 单个引用不合法、不存在或无权 → 该项 unavailable；只有读库等内部错误才使整批失败。调用方负责个数与长度上限。
func (s *Service) Resolve(ctx context.Context, threadID string, refs []string) ([]apigen.ThreadRef, error) {
	t, err := s.cfg.Store.Reader().GetThread(ctx, threadID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrThreadNotFound
	}
	if err != nil {
		return nil, err
	}
	rv := resolver{s: s, t: t, done: make(map[string]apigen.ThreadRef, len(refs))}
	out := make([]apigen.ThreadRef, len(refs))
	for i, raw := range refs {
		if prev, ok := rv.done[raw]; ok {
			out[i] = prev
			continue
		}
		ref, ok := Parse(raw)
		res := apigen.ThreadRef{Ref: raw, Kind: ref.Kind, Status: apigen.ThreadRefUnavailable}
		if ok {
			if err := rv.resolve(ctx, ref, &res); err != nil {
				return nil, err
			}
		}
		rv.done[raw] = res
		out[i] = res
	}
	return out, nil
}

// resolver 是一次 Resolve 的状态：同一原文只解析一次，模型目录只取一次。
type resolver struct {
	s      *Service
	t      db.Thread
	done   map[string]apigen.ThreadRef
	models map[string]modelcat.Model // 按 selector；nil = 还没取
}

// resolve 解析一个合法的引用；对象不存在或无权时不改 out（保持 unavailable）。
func (rv *resolver) resolve(ctx context.Context, ref Ref, out *apigen.ThreadRef) error {
	q := rv.s.cfg.Store.Reader()
	ok := func(id, title string) {
		out.Status, out.ID, out.Title = apigen.ThreadRefOk, &id, &title
	}
	switch ref.Kind {
	case KindThread:
		t := rv.t
		if ref.ID != AliasSelf {
			var err error
			if t, err = q.GetThread(ctx, ref.ID); errors.Is(err, sql.ErrNoRows) {
				return nil
			} else if err != nil {
				return err
			}
		}
		ok(t.ID, cmp.Or(t.Title, t.ID))
		out.State, out.Href = &t.State, new("/t/"+t.ID)
	case KindProject:
		id := ref.ID
		if id == AliasCurrent {
			if rv.t.ProjectID == nil {
				return nil
			}
			id = *rv.t.ProjectID
		}
		p, err := q.GetProject(ctx, id)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		} else if err != nil {
			return err
		}
		ok(p.ID, p.Name)
		out.Detail, out.Href = nonEmpty(deref(p.RepoUrl)), new("/projects/"+p.ID)
	case KindArtifact:
		if rv.s.cfg.Artifacts == nil {
			return nil
		}
		a, err := rv.s.cfg.Artifacts.Get(ctx, ref.ID)
		if oe, isOp := artifacts.AsOpError(err); isOp && oe.Code == artifacts.CodeNotFound {
			return nil
		} else if err != nil {
			return err
		}
		// 回收站里的、或没有该版本的都不可用
		v := a.Version
		if ref.Version != 0 {
			v = ref.Version
		}
		if a.Deleted() || v > a.Version {
			return nil
		}
		ok(a.ID, a.Title)
		out.Detail, out.Href, out.Version = new(artifactDetail(a, v)), new("/artifacts/"+a.ID), &v
	case KindSecret:
		m, found, err := rv.s.secret(ctx, rv.t.ID, ref.ID)
		if err != nil || !found {
			return err
		}
		ok(m.id, m.title())
		out.Detail = &m.scope
	case KindBox:
		if rv.s.cfg.Boxes == nil {
			return nil
		}
		b, err := rv.s.cfg.Boxes.Get(ctx, ref.ID)
		if be, isBox := errors.AsType[*boxes.Error](err); isBox && be.Code == boxes.CodeBoxNotFound {
			return nil
		} else if err != nil {
			return err
		}
		ok(b.Name, b.Name)
		state := string(b.State)
		out.State, out.Detail, out.Href = &state, &state, new("/boxes/"+b.Name)
	case KindItem:
		n, _ := strconv.ParseInt(ref.ID, 10, 64)
		it, err := q.GetWorkItemByNumber(ctx, n)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		} else if err != nil {
			return err
		}
		ok(ref.ID, it.Title)
		out.State, out.Href = &it.Status, new("/items/"+ref.ID)
	case KindModel:
		if rv.models == nil {
			rv.models = map[string]modelcat.Model{}
			for _, m := range rv.s.models(ctx) {
				rv.models[m.Provider+"/"+m.ID] = m
			}
		}
		m, found := rv.models[ref.ID]
		if !found {
			return nil
		}
		ok(ref.ID, cmp.Or(m.Name, m.ID))
		out.Detail = &m.Provider
	}
	return nil
}

// models 取中央模型目录（不强制刷新）。目录取不到（没配置协调宿主的 omp、omp 跑失败且没有上一份结果）时当作空：
// 模型引用只是显示元数据，不该让整批解析或列举失败；modelcat 自己记录失败原因。
func (s *Service) models(ctx context.Context) []modelcat.Model {
	if s.cfg.Models == nil {
		return nil
	}
	r, err := s.cfg.Models.Get(ctx, false)
	if err != nil {
		return nil
	}
	return r.Models
}

// secretMeta 是线程可以引用的一个对话密钥（不含值）。
type secretMeta struct {
	id, scope, label string
}

// title 是显示名：label，没有时 id。
func (m secretMeta) title() string { return cmp.Or(m.label, m.id) }

// secretRank 是同一 id 多行时的解析优先级（小者优先）：线程级 → 项目 → 全局，同 secrets 包注册给 Core 时的顺序。
func secretRank(scope string) int {
	switch scope {
	case secrets.ChatScopeThread:
		return 0
	case secrets.ChatScopeProject:
		return 1
	default:
		return 2
	}
}

// threadSecrets 返回线程可以引用的对话密钥：id 为空串时全部（按更新时间降序，同 id 取优先级最高的那行，位置取最先出现处），
// 否则只看这个 id。可见性在 SQL 里（ListThreadRefSecrets：不可信线程只有在该线程里粘贴的线程级密钥）。
func (s *Service) threadSecrets(ctx context.Context, threadID, id string) ([]secretMeta, error) {
	p := db.ListThreadRefSecretsParams{ThreadID: &threadID}
	if id != "" {
		p.ID = &id
	}
	rows, err := s.cfg.Store.Reader().ListThreadRefSecrets(ctx, p)
	if err != nil {
		return nil, err
	}
	at := make(map[string]int, len(rows))
	var out []secretMeta
	for _, r := range rows {
		m := secretMeta{id: r.ID, scope: r.Scope, label: deref(r.Label)}
		i, seen := at[r.ID]
		switch {
		case !seen:
			at[r.ID] = len(out)
			out = append(out, m)
		case secretRank(r.Scope) < secretRank(out[i].scope):
			out[i] = m
		}
	}
	return out, nil
}

// secret 按解析优先级取线程能引用的一个对话密钥。
func (s *Service) secret(ctx context.Context, threadID, id string) (secretMeta, bool, error) {
	ms, err := s.threadSecrets(ctx, threadID, id)
	if err != nil || len(ms) == 0 {
		return secretMeta{}, false, err
	}
	return ms[0], true, nil
}

// List 列出调用方线程 t（已由调用方校验：未归档的工作线程、属于发起请求的 orb）可以引用的对象；kind 为空串时全部，
// 按 ListKinds 的顺序。kind 不认得 → ErrUnknownKind。每类至多 MaxItems 项。
func (s *Service) List(ctx context.Context, t db.Thread, kind string) ([]apigen.LinkCtlRefItem, error) {
	kinds := ListKinds
	if kind != "" {
		if !slices.Contains(ListKinds, kind) {
			return nil, fmt.Errorf("%w %q: use one of %s", ErrUnknownKind, kind, strings.Join(ListKinds, ", "))
		}
		kinds = []string{kind}
	}
	out := []apigen.LinkCtlRefItem{}
	for _, k := range kinds {
		items, err := s.listKind(ctx, t, k)
		if err != nil {
			return nil, err
		}
		out = append(out, items[:min(len(items), MaxItems)]...)
	}
	return out, nil
}

func item(kind, id, title, detail string) apigen.LinkCtlRefItem {
	return apigen.LinkCtlRefItem{Ref: Scheme + kind + "/" + id, Kind: kind, Title: title, Detail: nonEmpty(detail)}
}

// listKind 列出一类（可能超过 MaxItems，由 List 截断）。
func (s *Service) listKind(ctx context.Context, t db.Thread, kind string) ([]apigen.LinkCtlRefItem, error) {
	q := s.cfg.Store.Reader()
	var out []apigen.LinkCtlRefItem
	switch kind {
	case KindThread:
		// 自己在最前（ref 给真实 id；别名 thread/self 写在 embedGuide 里），之后是 thread.list 能看到的线程
		out = append(out, item(KindThread, t.ID, cmp.Or(t.Title, t.ID), "this thread"))
		if s.cfg.Threads == nil {
			return out, nil
		}
		rel, err := s.cfg.Threads.RefThreads(ctx, t)
		if err != nil {
			return nil, err
		}
		for _, r := range rel {
			out = append(out, item(KindThread, r.Thread.ID, cmp.Or(r.Thread.Title, r.Thread.ID), r.Relation+" · "+r.Thread.State))
		}
	case KindProject:
		// 线程的项目在前，之后是线程 orb 上挂载的关联项目（M53，按挂载名）
		if t.ProjectID != nil {
			p, err := q.GetProject(ctx, *t.ProjectID)
			if err != nil && !errors.Is(err, sql.ErrNoRows) {
				return nil, err
			}
			if err == nil {
				out = append(out, item(KindProject, p.ID, p.Name, deref(p.RepoUrl)))
			}
		}
		if t.OrbID == nil {
			return out, nil
		}
		rows, err := q.ListOrbRepos(ctx, *t.OrbID)
		if err != nil {
			return nil, err
		}
		for _, r := range rows {
			if t.ProjectID == nil || r.ProjectID != *t.ProjectID {
				out = append(out, item(KindProject, r.ProjectID, r.Name, "linked · ~/workspace/linked/"+r.MountName))
			}
		}
	case KindArtifact:
		if s.cfg.Artifacts == nil {
			return nil, nil
		}
		f, err := s.artifactScope(ctx, t)
		if err != nil {
			return nil, err
		}
		as, err := s.cfg.Artifacts.List(ctx, f)
		if err != nil {
			return nil, err
		}
		for _, a := range as[:min(len(as), MaxItems)] {
			out = append(out, item(KindArtifact, a.ID, a.Title, artifactDetail(a, a.Version)))
		}
	case KindSecret:
		ms, err := s.threadSecrets(ctx, t.ID, "")
		if err != nil {
			return nil, err
		}
		for _, m := range ms {
			out = append(out, item(KindSecret, m.id, m.title(), m.scope))
		}
	case KindBox:
		// 同 box.call 的调用方规则：全自动 orb 上的线程不能用 box，也就不列
		o, err := s.orb(ctx, t)
		if err != nil || o.Automation || s.cfg.Boxes == nil {
			return nil, err
		}
		bs, err := s.cfg.Boxes.List(ctx)
		if err != nil {
			return nil, err
		}
		for _, b := range bs {
			out = append(out, item(KindBox, b.Name, b.Name, string(b.State)))
		}
	case KindModel:
		for _, m := range s.models(ctx) {
			out = append(out, item(KindModel, m.Provider+"/"+m.ID, cmp.Or(m.Name, m.ID), m.Provider))
		}
	}
	return out, nil
}

// orb 读线程所在的 orb；线程没有 orb 或 orb 行已不在时为零值。
func (s *Service) orb(ctx context.Context, t db.Thread) (db.Orb, error) {
	if t.OrbID == nil {
		return db.Orb{}, nil
	}
	o, err := s.cfg.Store.Reader().GetOrb(ctx, *t.OrbID)
	if errors.Is(err, sql.ErrNoRows) {
		return db.Orb{}, nil
	}
	return o, err
}

// artifactScope 是 list_artifacts 的范围（artifacts.orbCaller）：Runner 上或没有项目的线程只看得到自己创建或写过的，
// 其余看得到同项目的。
func (s *Service) artifactScope(ctx context.Context, t db.Thread) (artifacts.Filter, error) {
	o, err := s.orb(ctx, t)
	if err != nil {
		return artifacts.Filter{}, err
	}
	if orbs.IsRunner(o) || t.ProjectID == nil {
		return artifacts.Filter{ThreadID: t.ID}, nil
	}
	return artifacts.Filter{ProjectID: *t.ProjectID}, nil
}

// artifactDetail 是 artifact 的次要信息：类型化的取类型（docx 等），否则取 kind，再加版本，如 `web · v3`。
func artifactDetail(a artifacts.Artifact, version int) string {
	return fmt.Sprintf("%s · v%d", cmp.Or(a.Type, a.Kind), version)
}

func deref(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

func nonEmpty(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}
