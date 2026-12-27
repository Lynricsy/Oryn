package github

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/github/ghrefs"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

// zeroOID 在 updateRefs 里表示「不存在」：作旧值是新建，作新值是删除。
const zeroOID = "0000000000000000000000000000000000000000"

// stateTimeout 是删、建之后再看一眼分支的时限。
const stateTimeout = 10 * time.Second

const branchSnapshotQuery = `query($owner:String!,$name:String!,$after:String){viewer{login} repository(owner:$owner,name:$name){id viewerPermission isArchived defaultBranchRef{name} refs(refPrefix:"refs/heads/",first:100,after:$after,orderBy:{field:TAG_COMMIT_DATE,direction:DESC}){pageInfo{hasNextPage endCursor} nodes{name target{oid} associatedPullRequests(first:10,orderBy:{field:CREATED_AT,direction:DESC}){nodes{number title state isDraft url headRefName headRefOid baseRefName isCrossRepository headRepository{id} mergedAt}}}}}}`

// openPullsQuery 取开着的 PR 两头的分支：分支上的 PR 列表只有最近几个，也看不出谁要合进它。
const openPullsQuery = `query($owner:String!,$name:String!,$after:String){repository(owner:$owner,name:$name){pullRequests(states:OPEN,first:100,after:$after){pageInfo{hasNextPage endCursor} nodes{headRefName baseRefName isCrossRepository}}}}`

const moveBranchMutation = `mutation($repo:ID!,$ref:GitRefname!,$from:GitObjectID!,$to:GitObjectID!){updateRefs(input:{repositoryId:$repo,refUpdates:[{name:$ref,beforeOid:$from,afterOid:$to}]}){clientMutationId}}`

const branchStateQuery = `query($owner:String!,$name:String!,$ref:String!,$branch:String!,$oid:GitObjectID!){repository(owner:$owner,name:$name){viewerPermission isArchived ref(qualifiedName:$ref){target{oid} associatedPullRequests(states:OPEN,first:1){totalCount}} into:pullRequests(states:OPEN,baseRefName:$branch,first:1){totalCount} object(oid:$oid){oid}}}`

const repoIDQuery = `query($owner:String!,$name:String!){repository(owner:$owner,name:$name){id}}`

type pageInfo struct {
	HasNextPage bool   `json:"hasNextPage"`
	EndCursor   string `json:"endCursor"`
}

type gqlOID struct {
	OID string `json:"oid"`
}

type refPull struct {
	Number   int        `json:"number"`
	Title    string     `json:"title"`
	State    string     `json:"state"`
	IsDraft  bool       `json:"isDraft"`
	URL      string     `json:"url"`
	Head     string     `json:"headRefName"`
	HeadSHA  string     `json:"headRefOid"`
	Base     string     `json:"baseRefName"`
	Fork     bool       `json:"isCrossRepository"`
	MergedAt *time.Time `json:"mergedAt"`
	HeadRepo *struct {
		ID string `json:"id"`
	} `json:"headRepository"`
}

func canPush(permission string, archived bool) bool {
	return !archived && slices.Contains([]string{"ADMIN", "MAINTAIN", "WRITE"}, permission)
}

// projectOnGitHub 取项目与它在 github.com 上的 owner、name；项目不存在或仓库不在 github.com 时 ok 为 false。
func (s *Service) projectOnGitHub(ctx context.Context, projectID string) (prj db.Project, owner, name string, ok bool, err error) {
	prj, err = s.st.Q.GetProject(ctx, projectID)
	if err != nil {
		if isNoRows(err) {
			err = nil
		}
		return prj, "", "", false, err
	}
	full, ok := githubRepoPath(prj.RepoUrl)
	owner, name, _ = strings.Cut(full, "/")
	return prj, owner, name, ok, nil
}

// BranchSnapshot 以用户身份现查项目仓库的全部分支：头提交、PR、有没有保护，以及账号能不能删。项目不存在或仓库不在
// github.com 时返回 nil。
func (s *Service) BranchSnapshot(ctx context.Context, projectID string) (*ghrefs.Snapshot, error) {
	_, owner, name, ok, err := s.projectOnGitHub(ctx, projectID)
	if err != nil || !ok {
		return nil, err
	}
	// 先查谁还开着 PR，再查分支：中间新开的 PR 会出现在分支自己的列表里
	from, into := map[string]bool{}, map[string]bool{}
	vars := map[string]any{"owner": owner, "name": name}
	for {
		var out struct {
			Repository *struct {
				Pulls struct {
					PageInfo pageInfo  `json:"pageInfo"`
					Nodes    []refPull `json:"nodes"`
				} `json:"pullRequests"`
			} `json:"repository"`
		}
		if err := s.graphql(ctx, slotUser, openPullsQuery, vars, &out); err != nil {
			return nil, err
		}
		if out.Repository == nil {
			return nil, &ghError{Kind: kindNotFound, Status: 404, Msg: "repository not found"}
		}
		for _, p := range out.Repository.Pulls.Nodes {
			into[p.Base] = true
			if !p.Fork {
				from[p.Head] = true
			}
		}
		if !out.Repository.Pulls.PageInfo.HasNextPage {
			break
		}
		vars["after"] = out.Repository.Pulls.PageInfo.EndCursor
	}
	protected := map[string]bool{}
	if err := s.paged(ctx, slotUser, "/repos/"+owner+"/"+name+"/branches?protected=true&per_page=100", 20, func(raw json.RawMessage) error {
		var page []struct {
			Name string `json:"name"`
		}
		if err := json.Unmarshal(raw, &page); err != nil {
			return err
		}
		for _, b := range page {
			protected[b.Name] = true
		}
		return nil
	}); err != nil {
		return nil, err
	}

	snap := &ghrefs.Snapshot{}
	vars = map[string]any{"owner": owner, "name": name}
	for page := 0; ; page++ {
		var out struct {
			Viewer struct {
				Login string `json:"login"`
			} `json:"viewer"`
			Repository *struct {
				ID         string `json:"id"`
				Permission string `json:"viewerPermission"`
				Archived   bool   `json:"isArchived"`
				Default    *struct {
					Name string `json:"name"`
				} `json:"defaultBranchRef"`
				Refs struct {
					PageInfo pageInfo `json:"pageInfo"`
					Nodes    []struct {
						Name   string `json:"name"`
						Target gqlOID `json:"target"`
						Pulls  struct {
							Nodes []refPull `json:"nodes"`
						} `json:"associatedPullRequests"`
					} `json:"nodes"`
				} `json:"refs"`
			} `json:"repository"`
		}
		if err := s.graphql(ctx, slotUser, branchSnapshotQuery, vars, &out); err != nil {
			return nil, err
		}
		r := out.Repository
		if r == nil {
			return nil, &ghError{Kind: kindNotFound, Status: 404, Msg: "repository not found"}
		}
		snap.RepoID, snap.Login, snap.CanPush = r.ID, out.Viewer.Login, canPush(r.Permission, r.Archived)
		if r.Default != nil {
			snap.Default = r.Default.Name
		}
		for _, n := range r.Refs.Nodes {
			b := ghrefs.Branch{Name: n.Name, SHA: n.Target.OID, Protected: protected[n.Name], Target: into[n.Name], Open: from[n.Name]}
			for _, p := range n.Pulls.Nodes {
				if p.Fork {
					// 本仓库是 fork 时，从这个分支开给上游的 PR 也算在用；别人 fork 里的同名分支不算
					b.Open = b.Open || p.State == "OPEN" && p.HeadRepo != nil && p.HeadRepo.ID == r.ID
					continue
				}
				if p.Head != n.Name {
					continue
				}
				v := ghrefs.Pull{Number: p.Number, Title: p.Title, URL: p.URL, State: strings.ToLower(p.State), Draft: p.IsDraft, Base: p.Base, HeadSHA: p.HeadSHA}
				if p.MergedAt != nil {
					v.MergedAt = p.MergedAt.UnixMilli()
				}
				b.Open = b.Open || v.State == string(apigen.RepoPullOpen)
				b.Pulls = append(b.Pulls, v)
			}
			snap.Branches = append(snap.Branches, b)
		}
		if !r.Refs.PageInfo.HasNextPage {
			return snap, nil
		}
		if page+1 == branchPullsPages {
			snap.Truncated = true
			return snap, nil
		}
		vars["after"] = r.Refs.PageInfo.EndCursor
	}
}

// DeleteBranch 删掉 GitHub 上的分支 name，只在它还指着 sha 时删；RestoreBranch 用 sha 重建它，只在没有同名分支时建。
// repoID 为空时先查。detail 是 GitHub 拒绝时的原话。连不上、限流或身份失效时返回 err：分支多半没动，说不准的要再查。
func (s *Service) DeleteBranch(ctx context.Context, projectID, repoID, name, sha string) (res ghrefs.Result, detail string, err error) {
	return s.moveBranch(ctx, projectID, repoID, name, sha, zeroOID)
}

func (s *Service) RestoreBranch(ctx context.Context, projectID, repoID, name, sha string) (res ghrefs.Result, detail string, err error) {
	return s.moveBranch(ctx, projectID, repoID, name, zeroOID, sha)
}

func (s *Service) moveBranch(ctx context.Context, projectID, repoID, name, from, to string) (ghrefs.Result, string, error) {
	_, owner, repo, ok, err := s.projectOnGitHub(ctx, projectID)
	if err != nil {
		return "", "", err
	}
	if !ok {
		return "", "", fmt.Errorf("github: 项目 %s 的仓库不在 github.com", projectID)
	}
	if repoID == "" {
		var out struct {
			Repository *struct {
				ID string `json:"id"`
			} `json:"repository"`
		}
		if err := s.graphql(ctx, slotUser, repoIDQuery, map[string]any{"owner": owner, "name": repo}, &out); err != nil {
			return "", "", err
		}
		if out.Repository == nil {
			return ghrefs.Denied, "repository not found", nil
		}
		repoID = out.Repository.ID
	}
	ref := "refs/heads/" + name
	merr := s.graphql(ctx, slotUser, moveBranchMutation, map[string]any{"repo": repoID, "ref": ref, "from": from, "to": to}, nil)
	if merr == nil {
		return ghrefs.Done, "", nil
	}
	// 没读到完整回答时分支可能已经动了，被拒时原话说不清是哪一种：都看一眼分支现在在哪。刚才那次可能就是超时，另给时间
	sctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), stateTimeout)
	defer cancel()
	sha := to
	if to == zeroOID {
		sha = from
	}
	now, held, err := s.branchState(sctx, owner, repo, name, sha)
	if err != nil {
		return "", "", merr
	}
	var refused gqlError
	said := errors.As(merr, &refused)
	at := cmp.Or(now.SHA, zeroOID)
	switch {
	case at == to && (to != zeroOID || !said):
		return ghrefs.Done, "", nil
	case at == to:
		return ghrefs.Gone, "", nil
	case at != from:
		return ghrefs.Moved, "", nil
	case !said:
		return "", "", merr
	case !now.CanPush:
		return ghrefs.Denied, string(refused), nil
	case !held:
		return ghrefs.Missing, "", nil
	}
	return ghrefs.Ruled, string(refused), nil
}

// BranchNow 现查一个分支。
func (s *Service) BranchNow(ctx context.Context, projectID, name string) (ghrefs.Now, error) {
	_, owner, repo, ok, err := s.projectOnGitHub(ctx, projectID)
	if err != nil {
		return ghrefs.Now{}, err
	}
	if !ok {
		return ghrefs.Now{}, fmt.Errorf("github: 项目 %s 的仓库不在 github.com", projectID)
	}
	now, _, err := s.branchState(ctx, owner, repo, name, zeroOID)
	return now, err
}

// branchState 查分支 name 此刻的样子，以及提交 oid 在不在仓库里。
func (s *Service) branchState(ctx context.Context, owner, repo, name, oid string) (now ghrefs.Now, held bool, err error) {
	type count struct {
		Total int `json:"totalCount"`
	}
	var out struct {
		Repository *struct {
			Permission string `json:"viewerPermission"`
			Archived   bool   `json:"isArchived"`
			Ref        *struct {
				Target gqlOID `json:"target"`
				Pulls  count  `json:"associatedPullRequests"`
			} `json:"ref"`
			Into   count   `json:"into"`
			Object *gqlOID `json:"object"`
		} `json:"repository"`
	}
	vars := map[string]any{"owner": owner, "name": repo, "ref": "refs/heads/" + name, "branch": name, "oid": oid}
	if err := s.graphql(ctx, slotUser, branchStateQuery, vars, &out); err != nil {
		return now, false, err
	}
	r := out.Repository
	if r == nil {
		return now, false, &ghError{Kind: kindNotFound, Status: 404, Msg: "repository not found"}
	}
	now.CanPush, now.Target = canPush(r.Permission, r.Archived), r.Into.Total > 0
	if r.Ref != nil {
		now.SHA, now.Open = r.Ref.Target.OID, r.Ref.Pulls.Total > 0
	}
	return now, r.Object != nil, nil
}
