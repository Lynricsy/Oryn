// Package links 是项目关联（M53）：项目 A 可以把项目 B 的仓库挂载到自己线程的 orb 上（~/workspace/linked/<挂载名>）。
// 关联按方向分别存；REST（项目设置）、建线程时的缺省挂载与 orb 内的 `oryn repo` 共用这里的校验、命名与上限。
package links

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/links/mountname"
	"github.com/Lynricsy/Oryn/internal/orbs"
	"github.com/Lynricsy/Oryn/internal/store"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

const (
	// MaxPerProject 是每个项目的关联上限。
	MaxPerProject = 8
	// MaxMounts 是一台 orb 上挂载的关联仓库上限（建线程时一次选择的上限也是它）。
	MaxMounts = 8
	// MaxNote 是说明的最大字符数（rune）。
	MaxNote = 500
)

// 错误码。
const (
	CodeNotFound          = "not_found"
	CodeInvalid           = "invalid"
	CodeMountNameConflict = "mount_name_conflict"
	CodeLimit             = "link_limit"
)

// Error 是项目关联的业务错误。
type Error struct{ Code, Message string }

func (e *Error) Error() string { return e.Code + ": " + e.Message }

// Coded 让 threads 把它映射成同码的线程错误（建线程时解析挂载失败）。
func (e *Error) Coded() (code, message string) { return e.Code, e.Message }

func errf(code, msg string) *Error { return &Error{Code: code, Message: msg} }

// Config 是服务的可选配置。
type Config struct {
	// Now 缺省 time.Now。
	Now func() time.Time
	// Changed 在某项目的关联变了之后调用（关联两端各一次）；nil = 不通知。
	Changed func(projectID string)
}

// Service 是项目关联服务。
type Service struct {
	cfg Config
	st  *store.Store
}

// New 创建服务。
func New(cfg Config, st *store.Store) *Service {
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	return &Service{cfg: cfg, st: st}
}

// Available 报告项目能否被关联 / 挂载：未归档，且绑定了仓库地址或是 Oryn 托管仓库。
func Available(archivedAt *int64, repoURL *string, hosted bool) bool {
	return archivedAt == nil && (hosted || (repoURL != nil && *repoURL != ""))
}

// DefaultMountName 是关联项目 p 的缺省挂载名（未去重）：仓库地址最后一段；托管项目用项目名。
func DefaultMountName(p db.Project) string {
	if p.Hosted || p.RepoUrl == nil || *p.RepoUrl == "" {
		return mountname.Sanitize(p.Name)
	}
	return mountname.FromRepo(*p.RepoUrl)
}

// List 返回项目的关联（按挂载名）与关联了本项目的项目（按名字）。
func (s *Service) List(ctx context.Context, projectID string) ([]apigen.ProjectLink, []apigen.ProjectLinkRef, error) {
	if _, err := getProject(ctx, s.st.Q, projectID); err != nil {
		return nil, nil, err
	}
	rows, err := s.st.Q.ListProjectLinks(ctx, projectID)
	if err != nil {
		return nil, nil, err
	}
	links := make([]apigen.ProjectLink, 0, len(rows))
	for _, r := range rows {
		links = append(links, linkAPI(r))
	}
	by, err := s.st.Q.ListProjectLinkedBy(ctx, projectID)
	if err != nil {
		return nil, nil, err
	}
	refs := make([]apigen.ProjectLinkRef, 0, len(by))
	for _, r := range by {
		refs = append(refs, apigen.ProjectLinkRef{ProjectID: r.ProjectID, ProjectName: r.Name, MountName: r.MountName})
	}
	return links, refs, nil
}

// Put 新建或修改 projectID → linkedID 的关联；reverse 时同一事务里补上对方 → 本项目的关联（对方已有则不动）。
func (s *Service) Put(ctx context.Context, projectID, linkedID string, in apigen.PutProjectLinkRequest) (apigen.ProjectLink, error) {
	now := s.cfg.Now().UnixMilli()
	var out apigen.ProjectLink
	err := s.st.Tx(ctx, func(q *db.Queries) error {
		if _, err := getProject(ctx, q, projectID); err != nil {
			return err
		}
		linked, err := getProject(ctx, q, linkedID)
		if err != nil {
			return err
		}
		if err := checkTarget(projectID, linked); err != nil {
			return err
		}
		cur, err := q.GetProjectLink(ctx, db.GetProjectLinkParams{ProjectID: projectID, LinkedProjectID: linkedID})
		exists := err == nil
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		row := cur
		if !exists {
			row = db.ProjectLink{ProjectID: projectID, LinkedProjectID: linkedID}
		}
		if in.AutoMount != nil {
			row.AutoMount = *in.AutoMount
		}
		if in.Note != nil {
			note := strings.TrimSpace(*in.Note)
			if utf8.RuneCountInString(note) > MaxNote {
				return errf(CodeInvalid, "note must be at most 500 characters")
			}
			row.Note = note
		}
		switch {
		case in.MountName != nil:
			if !mountname.Valid(*in.MountName) {
				return errf(CodeInvalid, "mount name must match ^[a-z0-9][a-z0-9._-]{0,39}$")
			}
			row.MountName = *in.MountName
			taken, err := takenNames(ctx, q, projectID, linkedID)
			if err != nil {
				return err
			}
			if taken(row.MountName) {
				return errf(CodeMountNameConflict, "mount name "+row.MountName+" is already used by another link of this project")
			}
		case !exists:
			if row.MountName, err = defaultName(ctx, q, projectID, linked); err != nil {
				return err
			}
		}
		if err := insertLink(ctx, q, row, exists, now); err != nil {
			return err
		}
		if in.Reverse != nil && *in.Reverse {
			if err := s.reverse(ctx, q, projectID, linkedID, now); err != nil {
				return err
			}
		}
		rows, err := q.ListProjectLinks(ctx, projectID)
		if err != nil {
			return err
		}
		for _, r := range rows {
			if r.LinkedProjectID == linkedID {
				out = linkAPI(r)
			}
		}
		return nil
	})
	if err != nil {
		return apigen.ProjectLink{}, err
	}
	s.changed(projectID, linkedID)
	return out, nil
}

// reverse 在 linkedID 里补一条关联 projectID 的关联（autoMount 关、缺省挂载名、说明为空）；已有则不动。
func (s *Service) reverse(ctx context.Context, q *db.Queries, projectID, linkedID string, now int64) error {
	_, err := q.GetProjectLink(ctx, db.GetProjectLinkParams{ProjectID: linkedID, LinkedProjectID: projectID})
	if err == nil {
		return nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	self, err := getProject(ctx, q, projectID)
	if err != nil {
		return err
	}
	if err := checkTarget(linkedID, self); err != nil {
		return err
	}
	name, err := defaultName(ctx, q, linkedID, self)
	if err != nil {
		return err
	}
	return insertLink(ctx, q, db.ProjectLink{ProjectID: linkedID, LinkedProjectID: projectID, MountName: name}, false, now)
}

// Delete 删掉 projectID → linkedID 这一个方向的关联；已挂载的线程不受影响。
func (s *Service) Delete(ctx context.Context, projectID, linkedID string) error {
	n, err := s.st.Q.DeleteProjectLink(ctx, db.DeleteProjectLinkParams{ProjectID: projectID, LinkedProjectID: linkedID})
	if err != nil {
		return err
	}
	if n == 0 {
		return errf(CodeNotFound, "link not found")
	}
	s.changed(projectID, linkedID)
	return nil
}

// Resolve 把建线程时选的关联项目 id 解析成挂载：sel == nil 取 autoMount 且可用的关联；否则逐个取，
// 不在关联里或不可用 → invalid，超过 8 个 → invalid。重复的 id 只算一次。
func (s *Service) Resolve(ctx context.Context, projectID string, sel *[]string) ([]orbs.LinkedMount, error) {
	return s.resolve(ctx, projectID, sel, func(r db.ListProjectLinksRow) string { return r.LinkedProjectID })
}

// ResolveNames 同 Resolve，但按挂载名选（orb 内 `oryn thread new --link`、`oryn repo add`、助手的 create_thread）。
func (s *Service) ResolveNames(ctx context.Context, projectID string, names *[]string) ([]orbs.LinkedMount, error) {
	return s.resolve(ctx, projectID, names, func(r db.ListProjectLinksRow) string { return r.MountName })
}

func (s *Service) resolve(ctx context.Context, projectID string, sel *[]string, key func(db.ListProjectLinksRow) string) ([]orbs.LinkedMount, error) {
	rows, err := s.st.Q.ListProjectLinks(ctx, projectID)
	if err != nil {
		return nil, err
	}
	out := []orbs.LinkedMount{}
	if sel == nil {
		for _, r := range rows {
			if r.AutoMount && Available(r.ArchivedAt, r.RepoUrl, r.Hosted) {
				if orbs.RepoPaused(r.GithubRepoID, r.GithubBindStatus) {
					return nil, errf("github_repo_unavailable", r.Name+"："+orbs.RepoUnavailableMessage)
				}
				out = append(out, orbs.LinkedMount{ProjectID: r.LinkedProjectID, MountName: r.MountName})
			}
		}
		return out, nil
	}
	seen := map[string]bool{}
	for _, k := range *sel {
		if seen[k] {
			continue
		}
		seen[k] = true
		i := -1
		for j, r := range rows {
			if key(r) == k {
				i = j
				break
			}
		}
		if i < 0 {
			return nil, errf(CodeInvalid, "project has no linked repository "+k)
		}
		r := rows[i]
		if orbs.RepoPaused(r.GithubRepoID, r.GithubBindStatus) {
			return nil, errf("github_repo_unavailable", r.Name+"："+orbs.RepoUnavailableMessage)
		}
		if !Available(r.ArchivedAt, r.RepoUrl, r.Hosted) {
			return nil, errf(CodeInvalid, "linked project "+r.Name+" is archived or has no repository")
		}
		out = append(out, orbs.LinkedMount{ProjectID: r.LinkedProjectID, MountName: r.MountName})
	}
	if len(out) > MaxMounts {
		return nil, errf(CodeInvalid, "at most 8 linked repositories can be mounted")
	}
	return out, nil
}

func (s *Service) changed(ids ...string) {
	if s.cfg.Changed == nil {
		return
	}
	for _, id := range ids {
		s.cfg.Changed(id)
	}
}

func getProject(ctx context.Context, q *db.Queries, id string) (db.Project, error) {
	p, err := q.GetProject(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return p, errf(CodeNotFound, "project not found")
	}
	return p, err
}

// checkTarget 校验 target 能被 projectID 关联。
func checkTarget(projectID string, target db.Project) error {
	switch {
	case target.ID == projectID:
		return errf(CodeInvalid, "a project cannot link itself")
	case target.ArchivedAt != nil:
		return errf(CodeInvalid, "project "+target.Name+" is archived")
	case !Available(target.ArchivedAt, target.RepoUrl, target.Hosted):
		return errf(CodeInvalid, "project "+target.Name+" has no repository")
	}
	return nil
}

// takenNames 返回判断挂载名是否被 projectID 的其它关联（不含 exceptLinked）占用的函数：挂载名相同或环境变量名相同都算。
func takenNames(ctx context.Context, q *db.Queries, projectID, exceptLinked string) (func(string) bool, error) {
	rows, err := q.ListProjectLinks(ctx, projectID)
	if err != nil {
		return nil, err
	}
	names, keys := map[string]bool{}, map[string]bool{}
	for _, r := range rows {
		if r.LinkedProjectID == exceptLinked {
			continue
		}
		names[r.MountName] = true
		keys[mountname.EnvKey(r.MountName)] = true
	}
	return func(n string) bool { return names[n] || keys[mountname.EnvKey(n)] }, nil
}

func defaultName(ctx context.Context, q *db.Queries, projectID string, linked db.Project) (string, error) {
	taken, err := takenNames(ctx, q, projectID, linked.ID)
	if err != nil {
		return "", err
	}
	return mountname.Unique(DefaultMountName(linked), taken), nil
}

// insertLink 写入一条关联；新建时先查上限。
func insertLink(ctx context.Context, q *db.Queries, row db.ProjectLink, exists bool, now int64) error {
	if !exists {
		n, err := q.CountProjectLinks(ctx, row.ProjectID)
		if err != nil {
			return err
		}
		if n >= MaxPerProject {
			return errf(CodeLimit, "a project can link at most 8 projects")
		}
	}
	return q.UpsertProjectLink(ctx, db.UpsertProjectLinkParams{
		ProjectID: row.ProjectID, LinkedProjectID: row.LinkedProjectID, MountName: row.MountName,
		AutoMount: row.AutoMount, Note: row.Note, Now: now,
	})
}

func linkAPI(r db.ListProjectLinksRow) apigen.ProjectLink {
	out := apigen.ProjectLink{
		ProjectID: r.ProjectID, LinkedProjectID: r.LinkedProjectID, LinkedProjectName: r.Name,
		MountName: r.MountName, AutoMount: r.AutoMount, Note: r.Note,
		Available: Available(r.ArchivedAt, r.RepoUrl, r.Hosted),
	}
	if r.Hosted {
		out.Hosted = &r.Hosted
	}
	if l := orbs.RepoLabel(r.RepoUrl, r.Hosted); l != "" {
		out.Repo = &l
	}
	return out
}
