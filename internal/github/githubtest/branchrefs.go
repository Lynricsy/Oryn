package githubtest

import (
	"cmp"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"
)

// 本文件让清理分支的接口（internal/github/branchrefs.go）落到 GitRoot 下的裸仓库上：分支列表、哪些受保护、
// 按旧提交号删建分支。

const zeroOID = "0000000000000000000000000000000000000000"

// handleBranchRefs 认出清理分支用到的几条 GraphQL 并回答；不是时返回 false。调用方持锁。
func (s *Server) handleBranchRefs(w http.ResponseWriter, r *http.Request, query string, vars map[string]any) bool {
	str := func(k string) string { v, _ := vars[k].(string); return v }
	var kind string
	for _, k := range []string{"updateRefs(", "headRefOid baseRefName", "pullRequests(states:OPEN,first:100", "object(oid:$oid){oid}", "repository(owner:$owner,name:$name){id}}"} {
		if strings.Contains(query, k) {
			kind = k
		}
	}
	if kind == "" {
		return false
	}
	u := s.userOf(bearer(r))
	if kind == "updateRefs(" {
		rp := s.repoByNode(str("repo"))
		if rp == nil {
			writeJSON(w, http.StatusOK, map[string]any{"errors": []map[string]any{{"message": "Could not resolve to a node with the global id"}}})
			return true
		}
		err := s.moveRef(u, rp, str("ref"), str("from"), str("to"))
		if s.DropRefUpdates > 0 {
			s.DropRefUpdates--
			w.Header().Set("Content-Length", "100")
			_, _ = w.Write([]byte(`{"data"`)) // 改完了，但答复只送到一半
			panic(http.ErrAbortHandler)
		}
		if err != nil {
			writeJSON(w, http.StatusOK, map[string]any{"data": map[string]any{"updateRefs": nil}, "errors": []map[string]any{{"message": err.Error()}}})
			return true
		}
		writeJSON(w, http.StatusOK, map[string]any{"data": map[string]any{"updateRefs": map[string]any{"clientMutationId": nil}}})
		return true
	}
	rp, _ := s.lookupRepo(str("owner"), str("name"))
	if rp == nil {
		writeJSON(w, http.StatusOK, map[string]any{"data": map[string]any{"repository": nil},
			"errors": []map[string]any{{"message": "Could not resolve to a Repository"}}})
		return true
	}
	one := map[string]any{"hasNextPage": false, "endCursor": ""}
	repo := map[string]any{"id": RepoNodeID(rp.ID), "viewerPermission": s.viewerPermission(u, rp), "isArchived": false, "defaultBranchRef": map[string]any{"name": cmp.Or(rp.DefaultBranch, "main")}}
	switch kind {
	case "headRefOid baseRefName":
		nodes := []any{}
		for _, b := range s.bareBranches(rp.FullName) {
			pulls := []any{}
			for _, p := range slices.Backward(s.Pulls) {
				if p.RepoID == rp.ID && p.HeadRef == b[0] {
					pulls = append(pulls, refPullJSON(rp, p))
				}
			}
			if s.CrossPulls[b[0]] {
				v := refPullJSON(rp, &Pull{Issue: Issue{Number: 1, State: "open"}, HeadRef: b[0], HeadSHA: b[1], BaseRef: "main"})
				v["isCrossRepository"] = true
				pulls = append(pulls, v)
			}
			nodes = append(nodes, map[string]any{"name": b[0], "target": map[string]any{"oid": b[1]}, "associatedPullRequests": map[string]any{"nodes": pulls}})
		}
		repo["refs"] = map[string]any{"pageInfo": one, "nodes": nodes}
	case "pullRequests(states:OPEN,first:100":
		nodes := []any{}
		for _, p := range s.Pulls {
			if p.RepoID == rp.ID && p.State == "open" && p.MergedAt.IsZero() {
				nodes = append(nodes, refPullJSON(rp, p))
			}
		}
		repo["pullRequests"] = map[string]any{"pageInfo": one, "nodes": nodes}
	case "object(oid:$oid){oid}":
		var from, into int
		for _, p := range s.Pulls {
			if p.RepoID == rp.ID && p.State == "open" && p.MergedAt.IsZero() {
				if p.HeadRef == str("branch") && (p.HeadRepoID == 0 || p.HeadRepoID == rp.ID) {
					from++
				}
				if p.BaseRef == str("branch") {
					into++
				}
			}
		}
		repo["ref"], repo["object"], repo["into"] = nil, nil, map[string]any{"totalCount": into}
		if sha, _, ok := s.bareRef(rp.FullName, strings.TrimPrefix(str("ref"), "refs/")); ok {
			repo["ref"] = map[string]any{"target": map[string]any{"oid": sha}, "associatedPullRequests": map[string]any{"totalCount": from}}
		}
		if _, err := gitOut(s.barePath(rp.FullName), "cat-file", "-e", str("oid")); err == nil {
			repo["object"] = map[string]any{"oid": str("oid")}
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": map[string]any{"viewer": map[string]any{"login": u.Login}, "repository": repo}})
	return true
}

func refPullJSON(rp *Repo, p *Pull) map[string]any {
	v := map[string]any{"number": p.Number, "title": p.Title, "state": pullStateGQL(p), "isDraft": p.Draft,
		"url": fmt.Sprintf("https://github.com/%s/pull/%d", rp.FullName, p.Number), "headRefName": p.HeadRef, "headRefOid": p.HeadSHA,
		"baseRefName": p.BaseRef, "isCrossRepository": p.HeadRepoID != 0 && p.HeadRepoID != rp.ID, "mergedAt": nil,
		"headRepository": map[string]any{"id": RepoNodeID(cmp.Or(p.HeadRepoID, rp.ID))}}
	if !p.MergedAt.IsZero() {
		v["mergedAt"] = p.MergedAt.UTC().Format(time.RFC3339)
	}
	return v
}

func (s *Server) bareBranches(fullName string) [][2]string {
	out, err := gitOut(s.barePath(fullName), "for-each-ref", "--sort=-committerdate", "--format=%(refname:lstrip=2) %(objectname)", "refs/heads/")
	if err != nil {
		return nil
	}
	var list [][2]string
	for line := range strings.Lines(out) {
		name, sha, _ := strings.Cut(strings.TrimSpace(line), " ")
		list = append(list, [2]string{name, sha})
	}
	return list
}

func (s *Server) viewerPermission(u *User, rp *Repo) string {
	return cmp.Or(map[string]string{"admin": "ADMIN", "maintain": "MAINTAIN", "write": "WRITE"}[s.permOf(rp, u.Login)], "READ")
}

// moveRef 按旧值改裸仓库的分支，拒绝的理由照 GitHub 的说法。
func (s *Server) moveRef(u *User, rp *Repo, ref, from, to string) error {
	if p := s.viewerPermission(u, rp); p != "ADMIN" && p != "MAINTAIN" && p != "WRITE" {
		return fmt.Errorf("%s does not have the correct permissions to execute `UpdateRefs`", u.Login)
	}
	if msg := s.RefRules[strings.TrimPrefix(ref, "refs/heads/")]; msg != "" {
		return fmt.Errorf("%s", msg)
	}
	args := []string{"update-ref", ref, to, from}
	if to == zeroOID {
		args = []string{"update-ref", "-d", ref, from}
	}
	if _, err := gitOut(s.barePath(rp.FullName), args...); err != nil {
		return fmt.Errorf("Reference cannot be updated: %s", ref)
	}
	return nil
}

// protectedBranches 回答 GET …/branches?protected=true。
func (s *Server) protectedBranches(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rp, _ := s.lookupRepo(r.PathValue("owner"), r.PathValue("repo"))
	if rp == nil || !s.canRead(bearer(r), rp) {
		fail(w, http.StatusNotFound, "Not Found")
		return
	}
	out := []map[string]any{}
	for _, name := range s.ProtectedBranches {
		out = append(out, map[string]any{"name": name, "protected": true})
	}
	writeJSON(w, http.StatusOK, out)
}
