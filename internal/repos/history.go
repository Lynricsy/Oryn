package repos

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/store/db"
	"github.com/Lynricsy/Oryn/internal/transcript"
)

// 提交的归属（线程、role、PR 编号）、改动大小与按天汇总：提交列表与项目分析共用。

const (
	scanMax       = 50000    // 搜索、筛选与按天汇总至多看的提交数
	scanOutMax    = 64 << 20 // 上一项的输出上限
	linkChunk     = 5000     // 一次查关联线程的提交数或 PR 数
	statsInline   = 60       // 缺这么多以内的改动大小就地算完，更多的转到后台
	statsBatch    = 200      // 一个 git 进程算多少个提交
	statsFillMax  = 5000     // 后台至多补最近多少次合入
	statsTimeout  = 2 * time.Minute
	statsOutMax   = 64 << 20
	statsFileName = "oryn-commit-stats" // 镜像目录里的缓存文件：随镜像一起删除
	peopleRecent  = 500                 // 「谁在做」按最近多少次合入数
	peopleMax     = 8
)

// CommitsQuery 是提交列表的条件；Limit 为 nil 时取缺省。
type CommitsQuery struct {
	Ref, Path, Cursor string
	Limit             *int
	// FirstParent 只沿第一个父提交走：一次合入算一条
	FirstParent bool
	// Merge 是一个合并提交的 sha：只列它带进来的提交（不含它自己），忽略 Ref、Path、Q 与 Who
	Merge string
	// Q 按空白切成词，标题、作者、线程标题、role、编号、sha 里都要找得到
	Q string
	// Who 是 `agent:<agent>`、`role:<role>` 或 `author:<邮箱>`
	Who string
	// Stats 带上每个提交的改动大小
	Stats bool
}

var (
	pullTailRe  = regexp.MustCompile(`\(#(\d{1,9})\)$`)
	pullMergeRe = regexp.MustCompile(`^Merge pull request #(\d{1,9}) from `)
)

// pullNumber 从 GitHub 写的提交标题里取 PR 编号：`… (#123)` 或 `Merge pull request #123 from …`；没有时为 0。
func pullNumber(subject string) int {
	m := pullTailRe.FindStringSubmatch(subject)
	if m == nil {
		m = pullMergeRe.FindStringSubmatch(subject)
	}
	if m == nil {
		return 0
	}
	n, _ := strconv.Atoi(m[1])
	return n
}

// scanLog 读 tip 可达的提交骨架，新到旧，至多 scanMax 个。
func (s *Service) scanLog(ctx context.Context, dir, tip string, firstParent bool) ([]apigen.ProjectRepoCommit, error) {
	args := []string{"log", "--format=" + logFormat, "--max-count=" + strconv.Itoa(scanMax)}
	if firstParent {
		args = append(args, "--first-parent")
	}
	res, err := s.gitRead(ctx, dir, scanOutMax, errCommitNotFound, append(args, "--end-of-options", tip, "--")...)
	if err != nil {
		return nil, err
	}
	return parseLog(res.out), nil
}

func parseLog(out []byte) []apigen.ProjectRepoCommit {
	recs := records(out)
	list := make([]apigen.ProjectRepoCommit, 0, len(recs))
	for _, rec := range recs {
		if c, ok := parseCommit(rec); ok {
			list = append(list, c)
		}
	}
	return list
}

// attribute 给提交补上 PR 编号、关联线程，以及是谁做的：派线程时指定的 agent，没有指定时是提交那一刻线程正在用的 role。线程依次取：提交自己的记录；PR 编号（标题里写的，
// 或调用方已经填上的）关联的线程；合并提交带进来的那条分支末端的记录。查不到就留空，失败只记日志。
func (s *Service) attribute(ctx context.Context, prj db.Project, commits []apigen.ProjectRepoCommit) {
	shas := make([]string, 0, len(commits))
	for _, c := range commits {
		shas = append(shas, c.Sha)
		if len(c.Parents) > 1 {
			shas = append(shas, c.Parents[1])
		}
	}
	links := map[string]apigen.ProjectRepoThreadLink{}
	for part := range slices.Chunk(shas, linkChunk) {
		found, _ := s.threadsFor(ctx, prj, part)
		for k, v := range found {
			links[k] = v
		}
	}
	numbers := map[int64]bool{}
	for i := range commits {
		c := &commits[i]
		if n := pullNumber(c.Subject); n > 0 {
			c.Pull = &n
		}
		if c.Pull != nil && prj.GithubRepoID != nil {
			if _, ok := links[c.Sha]; !ok {
				numbers[int64(*c.Pull)] = true
			}
		}
	}
	pulls := s.pullThreads(ctx, prj, numbers)
	for i := range commits {
		c := &commits[i]
		l, ok := links[c.Sha]
		if !ok && c.Pull != nil {
			l, ok = pulls[int64(*c.Pull)]
		}
		if !ok && len(c.Parents) > 1 {
			l, ok = links[c.Parents[1]]
		}
		if ok {
			c.Thread = &l
		}
	}
	s.credit(ctx, commits)
}

// credit 按提交已经填上的线程写明是谁做的。
func (s *Service) credit(ctx context.Context, commits []apigen.ProjectRepoCommit) {
	threads := map[string]bool{}
	for _, c := range commits {
		if c.Thread != nil {
			threads[c.Thread.ID] = true
		}
	}
	agents := s.agentsOf(ctx, threads)
	for id := range agents {
		delete(threads, id) // 指定了 agent 的不用再看模型 role
	}
	roles := s.rolesOf(ctx, threads)
	for i := range commits {
		c := &commits[i]
		if c.Thread == nil {
			continue
		}
		if agent := agents[c.Thread.ID]; agent != "" {
			c.Role = &apigen.ProjectRepoRole{Role: agent, Agent: new(true)}
			continue
		}
		if role, alias := roles.at(c.Thread.ID, c.CommittedAt); role != "" {
			c.Role = &apigen.ProjectRepoRole{Role: role}
			if alias != "" {
				c.Role.Alias = &alias
			}
		}
	}
}

// pullThreads 只取这批提交需要的 PR 各自最早关联的线程。
func (s *Service) pullThreads(ctx context.Context, prj db.Project, numbers map[int64]bool) map[int64]apigen.ProjectRepoThreadLink {
	if len(numbers) == 0 || prj.GithubRepoID == nil {
		return nil
	}
	q := s.st.Reader()
	if len(numbers) > linkChunk {
		// 多批共用一个读快照，避免批次之间的关联变动只反映一半。
		tx, err := s.st.ReadDB.BeginTx(ctx, nil)
		if err != nil {
			slog.Warn("读取 PR 关联的线程", "project", prj.ID, "err", err)
			return nil
		}
		defer tx.Rollback()
		q = db.New(tx)
	}
	out := map[int64]apigen.ProjectRepoThreadLink{}
	for part := range slices.Chunk(slices.Sorted(maps.Keys(numbers)), linkChunk) {
		rows, err := q.ListRepoPullThreads(ctx, db.ListRepoPullThreadsParams{RepoID: *prj.GithubRepoID, Numbers: part})
		if err != nil {
			slog.Warn("读取 PR 关联的线程", "project", prj.ID, "err", err)
			return nil
		}
		for _, r := range rows {
			if _, ok := out[r.Number]; !ok {
				out[r.Number] = apigen.ProjectRepoThreadLink{ID: r.ThreadID, Title: r.Title, Source: apigen.RepoThreadPull}
			}
		}
	}
	return out
}

// agentsOf 是这些线程各自派出时指定的 agent；没有指定的不在里面。
func (s *Service) agentsOf(ctx context.Context, threads map[string]bool) map[string]string {
	out := map[string]string{}
	for part := range slices.Chunk(slices.Collect(maps.Keys(threads)), linkChunk) {
		rows, err := s.st.Reader().ListThreadAgents(ctx, part)
		if err != nil {
			slog.Warn("读取派线程时指定的 agent", "err", err)
			return out
		}
		for _, r := range rows {
			out[r.ID] = r.Agent
		}
	}
	return out
}

// roleTrail 是各线程的模型来源记录，按时间先后。
type roleTrail map[string][]transcript.Entry

func (s *Service) rolesOf(ctx context.Context, threads map[string]bool) roleTrail {
	out := roleTrail{}
	if len(threads) == 0 {
		return out
	}
	for part := range slices.Chunk(slices.Collect(maps.Keys(threads)), linkChunk) {
		rows, err := s.st.Reader().ListThreadsModelSourceEntries(ctx, part)
		if err != nil {
			slog.Warn("读取线程的模型来源记录", "err", err)
			return out
		}
		for _, r := range rows {
			out[r.ThreadID] = append(out[r.ThreadID], transcript.Entry{Type: r.Type, Payload: r.Payload, TS: r.Ts})
		}
	}
	return out
}

// at 返回线程在 ts（毫秒）那一刻正在用的 role 与别名；手动选的模型、还没有记录时为空。
func (t roleTrail) at(thread string, ts int64) (role, alias string) {
	es := t[thread]
	n := 0
	for n < len(es) && (es[n].TS == nil || *es[n].TS <= ts) {
		n++
	}
	return transcript.CurrentRole(es[:n])
}

// personKey 是提交归到的那个人：有 agent 或 role 按它，否则按作者邮箱（没有邮箱按名字）。格式同 CommitsQuery.Who。
func personKey(c *apigen.ProjectRepoCommit) string {
	if c.Role != nil && deref(c.Role.Agent) {
		return "agent:" + c.Role.Role
	}
	if c.Role != nil {
		return "role:" + c.Role.Role
	}
	return "author:" + strings.ToLower(cmp.Or(c.AuthorEmail, c.AuthorName))
}

// matchCommit 报告提交是否含有全部词（已小写）。
func matchCommit(c *apigen.ProjectRepoCommit, terms []string) bool {
	if len(terms) == 0 {
		return true
	}
	parts := []string{c.Subject, c.AuthorName, c.AuthorEmail}
	for _, p := range c.CoAuthors {
		parts = append(parts, p.Name)
	}
	if c.Thread != nil {
		parts = append(parts, c.Thread.Title)
	}
	if c.Role != nil {
		parts = append(parts, c.Role.Role, deref(c.Role.Alias))
	}
	if c.Pull != nil {
		parts = append(parts, "#"+strconv.Itoa(*c.Pull))
	}
	text := strings.ToLower(strings.Join(parts, "\n"))
	for _, t := range terms {
		if !strings.Contains(text, t) && !(len(t) >= 4 && strings.HasPrefix(c.Sha, t)) {
			return false
		}
	}
	return true
}

// ---------------------------------------------------------------- 改动大小

type commitStat struct {
	files, additions, deletions int
	// merged 是合并提交带进来的提交数（不含它自己）；不是合并时为 0
	merged int
	// first 是其中最早那个提交的标题：合入写成 `merge(web): …` 时靠它看出是新功能还是修复
	first string
}

// statCache 是一个镜像里算过的改动大小：提交不可变，算一次就写进镜像目录里的文件，重启后不必重算。
type statCache struct {
	mu      sync.Mutex
	loaded  bool
	stats   map[string]commitStat
	filling bool
}

func (s *Service) statsOf(dir string) *statCache {
	s.statMu.Lock()
	defer s.statMu.Unlock()
	c := s.statCaches[dir]
	if c == nil {
		c = &statCache{}
		s.statCaches[dir] = c
	}
	return c
}

// load 首次使用时读缓存文件；读不懂的行（写到一半断电）跳过，之后会重算。调用方须持有 c.mu。
func (c *statCache) load(dir string) {
	if c.loaded {
		return
	}
	c.loaded, c.stats = true, map[string]commitStat{}
	b, err := os.ReadFile(filepath.Join(dir, statsFileName))
	if err != nil {
		if !errors.Is(err, fs.ErrNotExist) {
			slog.Warn("读取提交改动大小的缓存", "dir", dir, "err", err)
		}
		return
	}
	if len(b) > 0 && b[len(b)-1] != '\n' {
		// 上次写到一半：补上换行，免得下一次追加接在残行后面
		if err := appendFile(filepath.Join(dir, statsFileName), []byte{'\n'}); err != nil {
			slog.Warn("修补提交改动大小的缓存", "dir", dir, "err", err)
		}
	}
	for line := range strings.Lines(string(b)) {
		f := strings.SplitN(strings.TrimSuffix(line, "\n"), " ", 6)
		if len(f) != 6 || !strings.HasSuffix(line, "\n") || !shaRe.MatchString(f[0]) {
			continue
		}
		var nums [4]int
		ok := true
		for i := range nums {
			n, err := strconv.Atoi(f[i+1])
			nums[i], ok = n, ok && err == nil
		}
		if ok {
			c.stats[f[0]] = commitStat{files: nums[0], additions: nums[1], deletions: nums[2], merged: nums[3], first: f[5]}
		}
	}
}

// commitStats 返回这些提交里已经算过的改动大小；compute 时把缺的现算并存下来。
func (s *Service) commitStats(ctx context.Context, dir string, commits []apigen.ProjectRepoCommit, compute bool) (map[string]commitStat, error) {
	c := s.statsOf(dir)
	out := make(map[string]commitStat, len(commits))
	var miss []apigen.ProjectRepoCommit
	c.mu.Lock()
	c.load(dir)
	for _, x := range commits {
		if st, ok := c.stats[x.Sha]; ok {
			out[x.Sha] = st
		} else {
			miss = append(miss, x)
		}
	}
	c.mu.Unlock()
	if !compute {
		return out, nil
	}
	for part := range slices.Chunk(miss, statsBatch) {
		got, err := s.computeStats(ctx, dir, part)
		if err != nil {
			return out, err
		}
		var lines bytes.Buffer
		c.mu.Lock()
		for sha, st := range got {
			out[sha] = st
			if _, ok := c.stats[sha]; !ok {
				c.stats[sha] = st
				fmt.Fprintf(&lines, "%s %d %d %d %d %s\n", sha, st.files, st.additions, st.deletions, st.merged, st.first)
			}
		}
		err = appendFile(filepath.Join(dir, statsFileName), lines.Bytes())
		c.mu.Unlock()
		if err != nil {
			slog.Warn("写入提交改动大小的缓存", "dir", dir, "err", err)
		}
	}
	return out, nil
}

func appendFile(path string, b []byte) error {
	if len(b) == 0 {
		return nil
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	_, werr := f.Write(b)
	return errors.Join(werr, f.Close())
}

// computeStats 算一批提交相对第一个父提交的改动（与提交详情同一口径：识别重命名），以及合并带进来多少提交。
func (s *Service) computeStats(ctx context.Context, dir string, commits []apigen.ProjectRepoCommit) (map[string]commitStat, error) {
	var in strings.Builder
	for _, c := range commits {
		in.WriteString(c.Sha + "\n")
	}
	res, err := s.git(ctx, gitRun{dir: dir, read: true, stdin: strings.NewReader(in.String()), limit: statsOutMax, timeout: statsTimeout},
		"log", "--no-walk=unsorted", "--first-parent", "-m", "-M", "--no-ext-diff", "--numstat", "--format=%x1e%H", "--stdin")
	if err != nil {
		return nil, err
	}
	if res.code != 0 {
		return nil, fmt.Errorf("git log --numstat: 退出码 %d: %s", res.code, res.stderr)
	}
	recs := strings.Split(string(res.out), "\x1e")[1:]
	if res.truncated && len(recs) > 0 {
		recs = recs[:len(recs)-1] // 最后一条不完整，留到下次
	}
	out := make(map[string]commitStat, len(recs))
	for _, rec := range recs {
		sha, body, _ := strings.Cut(rec, "\n")
		var st commitStat
		for line := range strings.Lines(body) {
			f := strings.SplitN(line, "\t", 3)
			if len(f) != 3 {
				continue
			}
			st.files++
			// 二进制文件写「-」，只计文件数
			a, _ := strconv.Atoi(f[0])
			d, _ := strconv.Atoi(f[1])
			st.additions += a
			st.deletions += d
		}
		out[strings.TrimSpace(sha)] = st
	}
	for _, c := range commits {
		st, ok := out[c.Sha]
		if !ok || len(c.Parents) < 2 {
			continue
		}
		// 合并提交自己总在第一行，最早的在最后；标题里没有换行（%s 会折成空格）
		res, err := s.gitRead(ctx, dir, statsOutMax, nil, "log", "--format=%s", c.Sha, "--not", c.Parents[0])
		if err != nil {
			return nil, err
		}
		subjects := strings.Split(strings.TrimSuffix(string(res.out), "\n"), "\n")
		if st.merged = len(subjects) - 1; st.merged > 0 {
			st.first = subjects[st.merged]
		}
		out[c.Sha] = st
	}
	return out, nil
}

// fillStats 在后台把最近 statsFillMax 次合入里缺的改动大小补齐，补完通知页面刷新；同一镜像同时只跑一个。
func (s *Service) fillStats(projectID, dir string, commits []apigen.ProjectRepoCommit) {
	c := s.statsOf(dir)
	c.mu.Lock()
	busy := c.filling
	c.filling = true
	c.mu.Unlock()
	if busy {
		return
	}
	done := func() {
		c.mu.Lock()
		c.filling = false
		c.mu.Unlock()
	}
	if !s.background(func(ctx context.Context) {
		_, err := s.commitStats(ctx, dir, commits, true)
		done()
		switch {
		case ctx.Err() != nil:
		case err != nil:
			slog.Warn("补提交的改动大小", "project", projectID, "err", err)
		default:
			s.changed(projectID)
		}
	}) {
		done()
	}
}

func applyStats(commits []apigen.ProjectRepoCommit, stats map[string]commitStat) {
	for i := range commits {
		if st, ok := stats[commits[i].Sha]; ok {
			commits[i].Stat = &apigen.ProjectRepoCommitStat{Files: st.files, Additions: st.additions, Deletions: st.deletions, Merged: st.merged}
			if st.first != "" {
				commits[i].Stat.FirstSubject = &st.first
			}
		}
	}
}

// mergeTitles 给 GitHub 合并提交（`Merge pull request #1 from …`）补上 PR 标题：它写在正文第一行。
func (s *Service) mergeTitles(ctx context.Context, dir string, commits []apigen.ProjectRepoCommit) {
	at := map[string]int{}
	args := []string{"log", "--no-walk=unsorted", "--format=%H%x1f%<(400,trunc)%b%x1e", "--end-of-options"}
	for i, c := range commits {
		if pullMergeRe.MatchString(c.Subject) {
			at[c.Sha] = i
			args = append(args, c.Sha)
		}
	}
	if len(at) == 0 {
		return
	}
	res, err := s.gitRead(ctx, dir, logOutMax, nil, append(args, "--")...)
	if err != nil {
		slog.Warn("读取合并提交的标题", "dir", dir, "err", err)
		return
	}
	for _, rec := range records(res.out) {
		sha, body, _ := strings.Cut(rec, "\x1f")
		line, _, _ := strings.Cut(strings.TrimSpace(body), "\n")
		if i, ok := at[sha]; ok && strings.TrimSpace(line) != "" {
			commits[i].Title = new(strings.TrimSpace(line))
		}
	}
}

// ---------------------------------------------------------------- 按天汇总与总数

// Activity 按天汇总 ref（空 = 基线分支）主线上的合入：每天几次、改了多少行，以及最近是谁在做。日期按 loc 算；
// who 不为空时只数这个人的。改动大小还没算完时那几天省略增删，statsPending 为 true，算完经 WS 通知。
func (s *Service) Activity(ctx context.Context, projectID, ref, who string, loc *time.Location) (apigen.ProjectRepoActivity, error) {
	ctx = browsing(ctx)
	out := apigen.ProjectRepoActivity{Days: []apigen.ProjectRepoActivityDay{}, People: []apigen.ProjectRepoPersonActivity{}}
	r, err := s.openRead(ctx, projectID)
	if err != nil {
		return out, err
	}
	if out.Ref, out.Commit, err = s.resolveRef(ctx, r, ref); err != nil {
		return out, err
	}
	commits, err := s.scanLog(ctx, r.dir, out.Commit, true)
	if err != nil {
		return out, err
	}
	s.attribute(ctx, r.prj, commits)
	out.People = people(commits)

	recent := commits[:min(len(commits), statsFillMax)]
	stats, _ := s.commitStats(ctx, r.dir, recent, false)
	if miss := len(recent) - len(stats); miss > statsInline {
		s.fillStats(projectID, r.dir, recent)
		out.StatsPending = true
	} else if miss > 0 {
		if stats, err = s.commitStats(ctx, r.dir, recent, true); err != nil {
			return out, err
		}
	}
	type sum struct {
		day      apigen.ProjectRepoActivityDay
		add, del int
		partial  bool
	}
	days := map[string]*sum{}
	order := []string{}
	for i := range commits {
		c := &commits[i]
		if who != "" && personKey(c) != who {
			continue
		}
		k := time.UnixMilli(c.CommittedAt).In(loc).Format(time.DateOnly)
		d := days[k]
		if d == nil {
			d = &sum{day: apigen.ProjectRepoActivityDay{Date: k}}
			days[k] = d
			order = append(order, k)
		}
		d.day.Count++
		st, ok := stats[c.Sha]
		d.partial = d.partial || !ok
		d.add += st.additions
		d.del += st.deletions
	}
	slices.Sort(order)
	for _, k := range slices.Backward(order) {
		d := days[k]
		if !d.partial {
			d.day.Additions, d.day.Deletions = &d.add, &d.del
		}
		out.Days = append(out.Days, d.day)
	}
	return out, nil
}

// people 数最近 peopleRecent 次合入各是谁做的，多的在前，至多 peopleMax 个。
func people(commits []apigen.ProjectRepoCommit) []apigen.ProjectRepoPersonActivity {
	at := map[string]int{}
	out := []apigen.ProjectRepoPersonActivity{}
	for i := range commits[:min(len(commits), peopleRecent)] {
		c := &commits[i]
		k := personKey(c)
		j, ok := at[k]
		if !ok {
			j = len(out)
			at[k] = j
			out = append(out, apigen.ProjectRepoPersonActivity{Key: k, Role: c.Role, Name: c.AuthorName, Email: c.AuthorEmail})
		}
		out[j].Count++
	}
	slices.SortStableFunc(out, func(a, b apigen.ProjectRepoPersonActivity) int { return cmp.Compare(b.Count, a.Count) })
	return out[:min(len(out), peopleMax)]
}

// Counts 返回基线分支的提交总数与主线合入数，以及分支、标签各有多少。
func (s *Service) Counts(ctx context.Context, projectID string) (apigen.ProjectRepoCounts, error) {
	ctx = browsing(ctx)
	var out apigen.ProjectRepoCounts
	r, err := s.openRead(ctx, projectID)
	if err != nil {
		return out, err
	}
	_, tip, err := s.resolveRef(ctx, r, "")
	if err != nil {
		return out, err
	}
	for dst, args := range map[*int64][]string{
		&out.Commits:  {"rev-list", "--count", "--end-of-options", tip, "--"},
		&out.Mainline: {"rev-list", "--count", "--first-parent", "--end-of-options", tip, "--"},
	} {
		res, err := s.gitRead(ctx, r.dir, 64, nil, args...)
		if err != nil {
			return out, err
		}
		if *dst, err = strconv.ParseInt(strings.TrimSpace(string(res.out)), 10, 64); err != nil {
			return out, err
		}
	}
	for dst, prefix := range map[*int64]string{&out.Branches: "refs/heads/", &out.Tags: "refs/tags/"} {
		res, err := s.gitRead(ctx, r.dir, refsOutMax, nil, "for-each-ref", "--count="+strconv.Itoa(refsMax), "--format=.", prefix)
		if err != nil {
			return out, err
		}
		*dst = int64(bytes.Count(res.out, []byte{'\n'}))
	}
	return out, nil
}
