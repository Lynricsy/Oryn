package repos

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"log/slog"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Lynricsy/Oryn/internal/apigen"
)

const (
	tagsMax         = 500  // 版本列表至多列出多少个标签
	compareMax      = 2000 // 两个版本之间至多列出多少次合入
	compareAreas    = 12   // 改动按顶层目录至多分成几块
	compareCacheMax = 64
	notesTTL        = 5 * time.Minute
	notesMax        = 64 << 10
	notesCacheMax   = 256
)

// versionRe 拆标签名：前缀（`desktop-`、`pkg@`，可空）、可选的 v、数字、余下部分。
var versionRe = regexp.MustCompile(`^(.*?)[vV]?(\d+(?:\.\d+)*)(.*)$`)

// tagGroup 把标签名分到一个系列：prefix 是版本号前面的名字（去掉连接符），数字后面还有内容（-rc.1、b2）的是预发布，
// `+build` 不算；没有版本号的标签 version 为 false。
func tagGroup(name string) (prefix string, prerelease, version bool) {
	m := versionRe.FindStringSubmatch(name)
	if m == nil {
		return "", false, false
	}
	rest, _, _ := strings.Cut(m[3], "+")
	return strings.TrimRight(m[1], "-_/@."), rest != "", true
}

// Tags 按创建时间从新到旧列出标签：属于哪个系列、上一版是谁、两版之间有多少提交，以及最近的正式版之后基线分支又走了多少。
// 上一版取同一系列里更早的一个；正式版跳过夹在中间的预发布。
func (s *Service) Tags(ctx context.Context, projectID string) (apigen.ProjectRepoTagList, error) {
	ctx = browsing(ctx)
	out := apigen.ProjectRepoTagList{Tags: []apigen.ProjectRepoTag{}}
	r, err := s.openRead(ctx, projectID)
	if err != nil {
		return out, err
	}
	if out.Base, out.BaseCommit, err = s.resolveRef(ctx, r, ""); err != nil {
		return out, err
	}
	res, err := s.gitRead(ctx, r.dir, refsOutMax, nil, "for-each-ref", "--sort=-version:refname", "--sort=-creatordate",
		"--count="+strconv.Itoa(tagsMax+1), "--format=%(objectname) %(*objectname) %(objecttype) %(*objecttype) %(creatordate:unix) %(refname)", "refs/tags/")
	if err != nil {
		return out, err
	}
	for line := range strings.Lines(string(res.out)) {
		f := strings.Split(strings.TrimSuffix(line, "\n"), " ")
		if len(f) != 6 || f[2] != "commit" && f[3] != "commit" {
			continue // 指向树、文件或另一个标签的标签没有版本可比
		}
		t := apigen.ProjectRepoTag{Name: strings.TrimPrefix(f[5], "refs/tags/"), Commit: cmp.Or(f[1], f[0]), TS: unixMs(f[4])}
		t.Prefix, t.Prerelease, t.Version = tagGroup(t.Name)
		out.Tags = append(out.Tags, t)
	}
	if len(out.Tags) > tagsMax {
		out.Tags, out.Truncated = out.Tags[:tagsMax], true
	}
	latest := -1
	for i := range out.Tags {
		t := &out.Tags[i]
		for _, p := range out.Tags[i+1:] {
			if p.Prefix == t.Prefix && p.Version == t.Version && (t.Prerelease || !p.Prerelease) {
				t.Previous = &p.Name
				break
			}
		}
		if latest < 0 || tagRank(*t) < tagRank(out.Tags[latest]) {
			latest = i
		}
	}
	g := s.loadGraph(ctx, r.dir, "--tags", "--end-of-options", out.BaseCommit, "--")
	sha := func(name *string) string {
		for _, t := range out.Tags {
			if name != nil && t.Name == *name {
				return t.Commit
			}
		}
		return ""
	}
	count := func(prev *string, to string) *apigen.ProjectRepoRangeCount {
		if g == nil {
			return nil
		}
		total, mainline := g.between(sha(prev), to)
		return &apigen.ProjectRepoRangeCount{Commits: total, Mainline: mainline}
	}
	for i := range out.Tags {
		out.Tags[i].Count = count(out.Tags[i].Previous, out.Tags[i].Commit)
	}
	if latest >= 0 {
		out.Latest = &out.Tags[latest].Name
	}
	out.Unreleased = count(out.Latest, out.BaseCommit)
	return out, nil
}

// tagRank 越小越像「当前版本」：没有前缀的正式版、没有前缀的预发布、带前缀的正式版、其余。
func tagRank(t apigen.ProjectRepoTag) int {
	switch {
	case !t.Version:
		return 3
	case t.Prefix == "" && !t.Prerelease:
		return 0
	case t.Prefix == "":
		return 1
	}
	return 2
}

// compareEntry 是两个提交之间文件差异的汇总；提交不变，结果就不变。
type compareEntry struct {
	files, additions, deletions int
	areas                       []apigen.ProjectRepoArea
}

// Compare 列出 from 之后到 to 为止的合入（沿第一个父提交，新到旧）与两者之间的文件差异；from 为空时从头算起，to 为空时取基线分支。
func (s *Service) Compare(ctx context.Context, projectID, from, to string) (apigen.ProjectRepoComparison, error) {
	ctx = browsing(ctx)
	out := apigen.ProjectRepoComparison{Commits: []apigen.ProjectRepoCommit{}, Areas: []apigen.ProjectRepoArea{}}
	r, err := s.openRead(ctx, projectID)
	if err != nil {
		return out, err
	}
	if _, out.To, err = s.resolveRef(ctx, r, to); err != nil {
		return out, err
	}
	revs := out.To
	if from != "" {
		_, sha, err := s.resolveRef(ctx, r, from)
		if err != nil {
			return out, err
		}
		out.From = &sha
		revs = sha + ".." + out.To
	}
	commits, err := s.scanLog(ctx, r.dir, revs, true)
	if err != nil {
		return out, err
	}
	out.Mainline = len(commits)
	if len(commits) > compareMax {
		commits, out.Truncated = commits[:compareMax], true
	}
	s.attribute(ctx, r.prj, commits)
	s.mergeTitles(ctx, r.dir, commits)
	stats, _ := s.commitStats(ctx, r.dir, commits, false)
	if miss := len(commits) - len(stats); miss > statsInline {
		s.fillStats(projectID, r.dir, commits)
		out.StatsPending = true
	} else if miss > 0 {
		if stats, err = s.commitStats(ctx, r.dir, commits, true); err != nil {
			return out, err
		}
	}
	applyStats(commits, stats)
	out.Commits = append(out.Commits, commits...)

	res, err := s.gitRead(ctx, r.dir, 64, nil, "rev-list", "--count", "--end-of-options", revs, "--")
	if err != nil {
		return out, err
	}
	if out.Total, err = strconv.Atoi(strings.TrimSpace(string(res.out))); err != nil {
		return out, err
	}
	d, err := s.compareFiles(ctx, r.dir, deref(out.From), out.To)
	if err != nil {
		return out, err
	}
	out.Files, out.Additions, out.Deletions, out.Areas = d.files, d.additions, d.deletions, append(out.Areas, d.areas...)
	return out, nil
}

// compareFiles 汇总两个提交之间的文件差异（识别重命名），按顶层目录分块，改得多的在前；根目录下的文件归到空名字。
func (s *Service) compareFiles(ctx context.Context, dir, from, to string) (compareEntry, error) {
	key := dir + "\x00" + from + "\x00" + to
	s.compareMu.Lock()
	e, ok := s.compareCache[key]
	s.compareMu.Unlock()
	if ok {
		return e, nil
	}
	res, err := s.git(ctx, gitRun{dir: dir, read: true, limit: statsOutMax, timeout: statsTimeout},
		"diff", "--numstat", "-z", "-M", "--no-ext-diff", "--end-of-options", cmp.Or(from, emptyTree), to, "--")
	if err != nil {
		return e, err
	}
	at := map[string]int{}
	recs := bytes.Split(res.out, []byte{0})
	for i := 0; i < len(recs); i++ {
		f := strings.SplitN(string(recs[i]), "\t", 3)
		if len(f) != 3 {
			continue
		}
		path := f[2]
		if path == "" && i+2 < len(recs) { // 重命名：后面跟旧路径与新路径
			path = string(recs[i+2])
			i += 2
		}
		add, _ := strconv.Atoi(f[0]) // 二进制文件是 `-`，算 0 行
		del, _ := strconv.Atoi(f[1])
		name, _, ok := strings.Cut(path, "/")
		if !ok {
			name = ""
		}
		j, seen := at[name]
		if !seen {
			j = len(e.areas)
			at[name] = j
			e.areas = append(e.areas, apigen.ProjectRepoArea{Name: name})
		}
		e.files, e.additions, e.deletions = e.files+1, e.additions+add, e.deletions+del
		e.areas[j].Files++
		e.areas[j].Lines += add + del
	}
	slices.SortStableFunc(e.areas, func(a, b apigen.ProjectRepoArea) int {
		return cmp.Or(cmp.Compare(b.Lines, a.Lines), cmp.Compare(a.Name, b.Name))
	})
	e.areas = e.areas[:min(len(e.areas), compareAreas)]
	s.compareMu.Lock()
	if len(s.compareCache) >= compareCacheMax {
		clear(s.compareCache)
	}
	s.compareCache[key] = e
	s.compareMu.Unlock()
	return e, nil
}

// notesEntry 是问一次 GitHub Release 的结果；reason 不为空时没问到。
type notesEntry struct {
	notes  apigen.ProjectRepoReleaseNotes
	at     time.Time
	reason apigen.ProjectRepoPullsIssueReason
}

// ReleaseNotes 返回标签的发布说明：先取 GitHub Release 的正文，没有时取附注标签自己的说明，都没有时 body 省略。GitHub 没问到时
// issue 写原因，retry 为真时马上再问一次。
func (s *Service) ReleaseNotes(ctx context.Context, projectID, tag string, retry bool) (apigen.ProjectRepoReleaseNotes, error) {
	ctx = browsing(ctx)
	var out apigen.ProjectRepoReleaseNotes
	if tag == "" || strings.ContainsAny(tag, "*?[\\ ~^:\x00\n") {
		return out, invalid("tag 不合法：%q", tag)
	}
	r, err := s.openRead(ctx, projectID)
	if err != nil {
		return out, err
	}
	res, err := s.gitRead(ctx, r.dir, notesMax, nil, "for-each-ref", "--format=%(refname)%1f%(objecttype)%1f%(contents:subject)%0a%0a%(contents:body)%1e", "refs/tags/"+tag)
	if err != nil {
		return out, err
	}
	own, found := "", false
	for _, rec := range strings.Split(string(res.out), "\x1e") {
		f := strings.SplitN(strings.TrimLeft(rec, "\n"), "\x1f", 3)
		if len(f) == 3 && f[0] == "refs/tags/"+tag {
			found = true
			if f[1] == "tag" {
				own = tagMessage(tag, f[2])
			}
		}
	}
	if !found {
		return out, errRefNotFound
	}
	if s.gh != nil {
		e := s.githubNotes(ctx, projectID, tag, retry)
		if e.notes.Body != nil {
			return e.notes, nil
		}
		if e.reason != "" {
			out.Issue = &apigen.ProjectRepoPullsIssue{Reason: e.reason}
		}
	}
	if own != "" {
		out.Body = &own
	}
	return out, nil
}

// tagMessage 是附注标签自己的说明；只有一行、又只是重复版本号的（`v0.4.0`、`Oryn 0.4.0`）不算说明。
func tagMessage(tag, msg string) string {
	msg = strings.TrimSpace(msg)
	version := tag
	if m := versionRe.FindStringSubmatch(tag); m != nil {
		version = m[2] + m[3]
	}
	if !strings.Contains(msg, "\n") && strings.Contains(msg, version) {
		return ""
	}
	return msg
}

// githubNotes 问 GitHub Release，结果缓存在内存里；没问到的过一会儿再问。
func (s *Service) githubNotes(ctx context.Context, projectID, tag string, retry bool) notesEntry {
	key := projectID + "\x00" + tag
	s.compareMu.Lock()
	e, ok := s.notesCache[key]
	s.compareMu.Unlock()
	ttl := notesTTL
	if e.reason != "" {
		ttl = pullsFailTTL
	}
	if ok && s.cfg.Now().Sub(e.at) < ttl && !(retry && e.reason != "") {
		return e
	}
	ctx, cancel := context.WithTimeout(ctx, pullsTimeout)
	defer cancel()
	body, url, err := s.gh.ReleaseNotes(ctx, projectID, tag)
	if errors.Is(err, context.Canceled) {
		return notesEntry{reason: apigen.RepoPullsUnreachable} // 页面关了：不记失败
	}
	e = notesEntry{at: s.cfg.Now()}
	if err != nil {
		slog.Warn("查 GitHub Release 的说明", "project", projectID, "tag", tag, "err", err)
		e.reason = pullsReason(err)
	} else if strings.TrimSpace(body) != "" {
		e.notes = apigen.ProjectRepoReleaseNotes{Body: &body, URL: &url}
	}
	s.compareMu.Lock()
	defer s.compareMu.Unlock()
	if len(s.notesCache) >= notesCacheMax {
		clear(s.notesCache)
	}
	s.notesCache[key] = e
	return e
}
