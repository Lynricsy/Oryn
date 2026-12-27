package repos

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/Lynricsy/Oryn/internal/apigen"
)

const (
	changesFileName  = "oryn-commit-files" // 镜像目录里的缓存文件：随镜像一起删除
	analysisCacheMax = 8                   // 至多留几个项目拼好的结果
)

// fileChange 是一次合入里一个文件的改动；二进制文件的增删为 0。
type fileChange struct {
	Path string `json:"p"`
	Old  string `json:"o,omitempty"` // 改名前的路径
	Add  int    `json:"a,omitempty"`
	Del  int    `json:"d,omitempty"`
}

// changesLine 是缓存文件的一行。提交不可变，算一次就够。
type changesLine struct {
	Sha   string       `json:"s"`
	Files []fileChange `json:"f"`
}

// changesFill 是一个镜像正在进行的首次计算；done 是已经算好的合入数。
type changesFill struct {
	failed  bool // 上一轮没算完就出错了，还没告诉页面
	mu      sync.Mutex
	running bool
	done    int
}

// analysisEntry 是一个项目在 commit 那一刻拼好的文件表与每次合入的改动，与合入列表同序。
type analysisEntry struct {
	commit  string
	files   []apigen.ProjectRepoAnalysisFile
	changes [][]int
}

// Analysis 返回基线分支主线上最近的合入各改了哪些文件、多少行，以及现在每个文件有多少行；怎么分组、怎么画由页面决定。
// 第一次要把每次合入的改动都算一遍，在后台做：其间 pending 为 true，只给进度，算完经 WS 通知。
func (s *Service) Analysis(ctx context.Context, projectID string) (apigen.ProjectRepoAnalysis, error) {
	ctx = browsing(ctx)
	out := apigen.ProjectRepoAnalysis{Files: []apigen.ProjectRepoAnalysisFile{}, Commits: []apigen.ProjectRepoAnalysisCommit{}}
	r, err := s.openRead(ctx, projectID)
	if err != nil {
		return out, err
	}
	if out.Ref, out.Commit, err = s.resolveRef(ctx, r, ""); err != nil {
		return out, err
	}
	commits, err := s.scanLog(ctx, r.dir, out.Commit, true)
	if err != nil {
		return out, err
	}
	if len(commits) > statsFillMax {
		commits, out.Truncated = commits[:statsFillMax], true
	}
	out.Total = len(commits)

	s.analysisMu.Lock()
	e, ok := s.analysisCache[projectID]
	s.analysisMu.Unlock()
	if !ok || e.commit != out.Commit {
		have, err := loadChanges(r.dir)
		if err != nil {
			return out, err
		}
		miss := slices.DeleteFunc(slices.Clone(commits), func(c apigen.ProjectRepoCommit) bool {
			_, ok := have[c.Sha]
			return ok
		})
		// 在途的那一轮还要算每次合入的大小：等它做完，不在这里重算一遍
		done, busy, err := s.fillChanges(projectID, r.dir, commits, miss)
		if err != nil {
			return out, err
		}
		if busy {
			out.Done, out.Pending = done, true
			return out, nil
		}
		if err := s.addChanges(ctx, r.dir, miss, have); err != nil {
			return out, err
		}
		if e, err = s.composeAnalysis(ctx, r.dir, out.Commit, commits, have); err != nil {
			return out, err
		}
		s.analysisMu.Lock()
		if len(s.analysisCache) >= analysisCacheMax {
			clear(s.analysisCache)
		}
		s.analysisCache[projectID] = e
		s.analysisMu.Unlock()
	}
	out.Done, out.Files = out.Total, e.files

	s.attribute(ctx, r.prj, commits)
	s.mergeTitles(ctx, r.dir, commits)
	stats, err := s.commitStats(ctx, r.dir, commits, true) // 首次计算时一起算好了，这里只补新的
	if err != nil {
		return out, err
	}
	out.Commits = make([]apigen.ProjectRepoAnalysisCommit, len(commits))
	for i, c := range commits {
		out.Commits[i] = apigen.ProjectRepoAnalysisCommit{
			Sha: c.Sha, Subject: c.Subject, Title: c.Title, AuthorName: c.AuthorName, AuthorEmail: c.AuthorEmail,
			CommittedAt: c.CommittedAt, Pull: c.Pull, Role: c.Role, Thread: c.Thread, Changes: e.changes[i],
		}
		if first := stats[c.Sha].first; first != "" {
			out.Commits[i].FirstSubject = &first
		}
	}
	return out, nil
}

// fillChanges 在 miss（新的在前）较多时由后台补齐，返回已经算好的合入数与是否正在算；同一镜像同时只跑一个。
// 上一轮失败时返回一次错误，由主人决定要不要再试。
func (s *Service) fillChanges(projectID, dir string, commits, miss []apigen.ProjectRepoCommit) (done int, busy bool, err error) {
	s.analysisMu.Lock()
	f := s.changesFills[dir]
	if f == nil {
		f = &changesFill{}
		s.changesFills[dir] = f
	}
	s.analysisMu.Unlock()
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.running {
		return f.done, true, nil
	}
	if f.failed {
		f.failed = false
		return 0, false, errAnalysisFailed
	}
	if len(miss) <= statsInline {
		return 0, false, nil
	}
	f.running, f.done = true, len(commits)-len(miss)
	stop := func(failed bool) {
		f.mu.Lock()
		f.running, f.failed = false, failed
		f.mu.Unlock()
	}
	if !s.background(func(ctx context.Context) {
		var err error
		for part := range slices.Chunk(miss, statsBatch) {
			if err = s.addChanges(ctx, dir, part, nil); err != nil {
				break
			}
			if _, err = s.commitStats(ctx, dir, part, true); err != nil {
				break
			}
			f.mu.Lock()
			f.done += len(part)
			f.mu.Unlock()
		}
		stop(err != nil && ctx.Err() == nil)
		switch {
		case ctx.Err() != nil:
		case err != nil:
			slog.Warn("算每次合入改了哪些文件", "project", projectID, "err", err)
		default:
			s.changed(projectID)
		}
	}) {
		f.running = false
	}
	return f.done, true, nil
}

// loadChanges 读缓存文件；读不懂的行（写到一半断电）跳过，之后会重算。
func loadChanges(dir string) (map[string][]fileChange, error) {
	out := map[string][]fileChange{}
	b, err := os.ReadFile(filepath.Join(dir, changesFileName))
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return out, nil
		}
		return nil, err
	}
	for line := range bytes.Lines(b) {
		var l changesLine
		if json.Unmarshal(line, &l) == nil && shaRe.MatchString(l.Sha) {
			out[l.Sha] = l.Files
		}
	}
	return out, nil
}

// addChanges 算这些提交改了哪些文件，追加到缓存文件；into 不为 nil 时也放进去。
func (s *Service) addChanges(ctx context.Context, dir string, commits []apigen.ProjectRepoCommit, into map[string][]fileChange) error {
	if len(commits) == 0 {
		return nil
	}
	got, err := s.computeChanges(ctx, dir, commits)
	if err != nil {
		return err
	}
	// 每行前面都换行：上次写到一半的残行不会和这次的接在一起
	var buf bytes.Buffer
	for _, sha := range slices.Sorted(maps.Keys(got)) {
		b, err := json.Marshal(changesLine{Sha: sha, Files: got[sha]})
		if err != nil {
			return err
		}
		buf.WriteByte('\n')
		buf.Write(b)
	}
	buf.WriteByte('\n')
	if into != nil {
		maps.Copy(into, got)
	}
	if err := appendFile(filepath.Join(dir, changesFileName), buf.Bytes()); err != nil {
		return fmt.Errorf("写入每次合入的改动: %w", err)
	}
	return nil
}

// computeChanges 算一批提交相对第一个父提交改了哪些文件（与改动大小同一口径：识别重命名）。
func (s *Service) computeChanges(ctx context.Context, dir string, commits []apigen.ProjectRepoCommit) (map[string][]fileChange, error) {
	var in strings.Builder
	for _, c := range commits {
		in.WriteString(c.Sha + "\n")
	}
	res, err := s.git(ctx, gitRun{dir: dir, read: true, stdin: strings.NewReader(in.String()), limit: statsOutMax, timeout: statsTimeout},
		"log", "--no-walk=unsorted", "--first-parent", "-m", "-M", "--no-ext-diff", "--numstat", "-z", "--format=%x1e%H", "--stdin")
	if err != nil {
		return nil, err
	}
	if res.code != 0 {
		return nil, fmt.Errorf("git log --numstat: 退出码 %d: %s", res.code, res.stderr)
	}
	if res.truncated {
		if len(commits) == 1 {
			return nil, fmt.Errorf("提交 %s 的改动清单太大", commits[0].Sha)
		}
		// 输出超过上限：对半分开再算
		out, err := s.computeChanges(ctx, dir, commits[:len(commits)/2])
		if err != nil {
			return nil, err
		}
		rest, err := s.computeChanges(ctx, dir, commits[len(commits)/2:])
		maps.Copy(out, rest)
		return out, err
	}
	out := make(map[string][]fileChange, len(commits))
	sha := ""
	fields := strings.Split(string(res.out), "\x00")
	for i := 0; i < len(fields); i++ {
		f := strings.TrimPrefix(fields[i], "\n")
		if h, ok := strings.CutPrefix(f, "\x1e"); ok && shaRe.MatchString(h) {
			sha = h
			out[sha] = []fileChange{}
			continue
		}
		c, ok := numstat(f)
		if !ok || sha == "" {
			continue
		}
		if c.Path == "" && i+2 < len(fields) { // 改名：后面两段是旧路径与新路径
			c.Old, c.Path = fields[i+1], fields[i+2]
			i += 2
		}
		out[sha] = append(out[sha], c)
	}
	return out, nil
}

// numstat 解析 `增\t删\t路径`；二进制文件写「-」，增删按 0。改名的路径为空。
func numstat(f string) (fileChange, bool) {
	p := strings.SplitN(f, "\t", 3)
	if len(p) != 3 {
		return fileChange{}, false
	}
	a, _ := strconv.Atoi(p[0])
	d, _ := strconv.Atoi(p[1])
	return fileChange{Path: p[2], Add: a, Del: d}, true
}

// composeAnalysis 把每次合入的改动对到文件表上：改过名的文件沿用现在的名字，已经删掉的文件不写行数。
func (s *Service) composeAnalysis(ctx context.Context, dir, commit string, commits []apigen.ProjectRepoCommit, have map[string][]fileChange) (analysisEntry, error) {
	e := analysisEntry{commit: commit, files: []apigen.ProjectRepoAnalysisFile{}, changes: make([][]int, len(commits))}
	res, err := s.git(ctx, gitRun{dir: dir, read: true, limit: statsOutMax, timeout: statsTimeout},
		"diff", "--numstat", "-z", "--no-renames", "--no-ext-diff", "--end-of-options", emptyTree, commit, "--")
	if err != nil {
		return e, err
	}
	if res.code != 0 || res.truncated {
		return e, fmt.Errorf("git diff --numstat: 退出码 %d: %s", res.code, res.stderr)
	}
	ids := map[string]int{}
	for f := range strings.SplitSeq(string(res.out), "\x00") {
		if c, ok := numstat(f); ok {
			ids[c.Path] = len(e.files)
			e.files = append(e.files, apigen.ProjectRepoAnalysisFile{Path: c.Path, Lines: &c.Add})
		}
	}
	id := func(path string) int {
		n, ok := ids[path]
		if !ok {
			n = len(e.files)
			ids[path] = n
			e.files = append(e.files, apigen.ProjectRepoAnalysisFile{Path: path})
		}
		return n
	}
	// 从新到旧走：遇到改名后，更早的提交里那个旧名字指的就是现在这个文件
	for i, c := range commits {
		fs := have[c.Sha]
		row := make([]int, 0, len(fs)*3)
		renamed := map[string]int{}
		for _, f := range fs {
			n := id(f.Path)
			row = append(row, n, f.Add, f.Del)
			if f.Old != "" {
				renamed[f.Old] = n
			}
		}
		maps.Copy(ids, renamed)
		e.changes[i] = row
	}
	return e, nil
}
