package keep

import (
	"archive/tar"
	"bytes"
	"cmp"
	"context"
	"crypto/sha1" //nolint:gosec // git 的 pack 校验和
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/ids"
	"github.com/Lynricsy/Oryn/internal/orbs"
	"github.com/Lynricsy/Oryn/internal/store/db"
	"github.com/Lynricsy/Oryn/internal/threads"
)

// 没推送的代码：每轮结束后按 orb 逐个仓库比对，只取增量的 pack。推送之后没有剩下的就删掉这一行。

const (
	repoPrefix = "kpr"
	// rebaseMin 是增量累计到多大才考虑重存一份完整的：再小的话，省下的空间不值得多写一遍。
	rebaseMin = 1 << 20
	// restoreTimeout 是放回一个仓库的上限：与 orbd 单次 git 调用的上限同一量级，还要算上缺提交时重新 fetch。
	restoreTimeout = 10 * time.Minute
)

// ErrNotRestorable 表示这一份就来自线程现在的环境，没有可放回的地方。
var ErrNotRestorable = errors.New("keep: this copy comes from the environment the thread is using")

// ErrBusy 表示环境里有 agent 在干活，这时放回会和它抢同一批文件。
var ErrBusy = errors.New("keep: an agent is working in this environment")

// errKeepingOff 表示取的途中主人关掉了开关：这一轮不登记。errRepoChanged 表示上一份途中被主人删掉，增量没了底本。
var (
	errKeepingOff = errors.New("keep: keeping unpushed code was turned off")
	// errRepoReplaced 表示这个路径上已经是另一个仓库（删掉后重新克隆的）。
	errRepoReplaced = errors.New("keep: the repository at this path is not the one that was kept")
	errRepoChanged  = errors.New("keep: the previous copy was deleted while this one was being saved")
)

func metaAAD(id string) string   { return "kept-repo/" + id }
func resultAAD(id string) string { return "kept-repo-result/" + id }

func (s *Service) markCode(threadID string) {
	// 和文件同步一样，在 stop 开始等待前登记；线程回调可能晚于队列关闭。
	s.files.mu.Lock()
	defer s.files.mu.Unlock()
	if s.files.closed {
		return
	}
	// 回调里不能等数据库：查线程在哪台 orb 上放到后台
	s.files.wg.Go(func() {
		th, err := s.st.Reader().GetThread(context.Background(), threadID)
		if err != nil || th.OrbID == nil || th.Kind != "work" {
			return
		}
		s.code.mark(*th.OrbID)
	})
}

func (s *Service) sweepCode(ctx context.Context) error { return s.st.Q.SweepKeptRepos(ctx) }

func (s *Service) setCodePending(ctx context.Context, orbID, reason string) error {
	row, err := s.st.Reader().GetKeptCodePending(ctx, orbID)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		if reason == "" {
			return nil
		}
	case err != nil:
		return err
	case row.Reason == reason:
		return nil
	}
	if reason == "" {
		err = s.st.Q.ClearKeptCodePending(ctx, orbID)
	} else {
		err = s.st.Q.SetKeptCodePending(ctx, db.SetKeptCodePendingParams{OrbID: orbID, Reason: reason, Since: s.cfg.Now().UnixMilli()})
	}
	if err == nil && s.cfg.Changed != nil {
		s.cfg.Changed(ctx, orbID)
	}
	return err
}

// keptTips 是一份留存里的全部提交，下一次的增量以它们为起点。
func keptTips(k apigen.OrbKeepRepo) []string {
	var out []string
	add := func(s string) {
		if s != "" && !slices.Contains(out, s) {
			out = append(out, s)
		}
	}
	if k.Snapshot != nil {
		add(*k.Snapshot)
	}
	if k.Head != nil {
		add(*k.Head)
	}
	for _, r := range k.Refs {
		add(r.Sha)
	}
	return out
}

func (s *Service) syncCode(ctx context.Context, orbID string) error {
	o, err := s.st.Reader().GetOrb(ctx, orbID)
	if errors.Is(err, sql.ErrNoRows) || err == nil && (o.State == orbs.StateDeleted || orbs.IsRunner(o)) {
		return nil
	}
	if err != nil {
		return err
	}
	if off, err := s.st.Reader().KeepingCodeOff(ctx, orbID); err != nil || off {
		return err
	}
	resp, err := s.o.KeepRepos(ctx, orbID, http.MethodGet, "/keep/repos", nil)
	if err != nil {
		return err
	}
	var list apigen.OrbKeepRepoList
	err = json.NewDecoder(resp.Body).Decode(&list)
	_ = resp.Body.Close()
	if err != nil {
		return fmt.Errorf("list repositories: %w", err)
	}
	rows, err := s.st.Reader().ListKeptRepos(ctx, orbID)
	if err != nil {
		return err
	}
	have, gone := map[string]db.KeptRepo{}, map[string]db.KeptRepo{}
	for _, r := range rows {
		if r.GoneAt == nil {
			have[r.Path] = r
		} else {
			gone[r.Path+"\x00"+r.Tag] = r
		}
	}
	changed := false
	var failed error
	whole := true // 清单里的每一个都看过了
	for _, k := range list.Repos {
		old, ok := have[k.Path]
		if back, was := gone[k.Path+"\x00"+k.Tag]; !ok && was { // 只是一时没看到
			if err := s.st.Q.SetKeptRepoGone(ctx, db.SetKeptRepoGoneParams{ID: back.ID}); err != nil {
				return err
			}
			old, ok, changed = back, true, true
		}
		delete(have, k.Path)
		var err error
		switch {
		case k.Problem != nil && *k.Problem == apigen.OrbKeepRepoProblemFailed: // 上一份留着
			err = errors.New(deref(k.Detail))
		case k.Clean:
			if !ok {
				break
			}
			if err = s.sameRepo(ctx, orbID, k.Path, old); err == nil {
				err, changed = s.st.Q.DeleteKeptRepo(ctx, old.ID), true
			}
		case ok && old.Tag == k.Tag && !s.repoGone(ctx, old):
		default:
			var prev *db.KeptRepo
			if ok {
				prev = &old
				if m, merr := s.repoMeta(old); merr == nil && k.Problem != nil && m.Repo.Problem == nil {
					err = errRepoReplaced // .git 被删掉，只剩文件：之前存下的提交不能换成一条「不是仓库」
					break
				}
			}
			err = s.keepRepo(ctx, orbID, k, prev)
			if errors.Is(err, errRepoChanged) {
				err = s.keepRepo(ctx, orbID, k, nil)
			}
			changed = changed || err == nil
		}
		if errors.Is(err, errRepoReplaced) { // 原来那个仓库已经不在：它的留存另外留着，现在这个从头存
			if err = s.setGone(ctx, old); err == nil {
				if changed = true; !k.Clean {
					err = s.keepRepo(ctx, orbID, k, nil)
				}
			}
		}
		if errors.Is(err, errKeepingOff) {
			return nil
		}
		if err != nil {
			if ctx.Err() != nil || errors.Is(err, orbs.ErrOrbNotReady) {
				failed, whole = err, false
				break
			}
			failed = errors.Join(failed, fmt.Errorf("%s: %w", k.Path, err))
		}
	}
	if whole {
		for _, r := range have { // 环境里没有这个仓库了：可能是误删的，留着由主人决定
			if err := s.setGone(ctx, r); err != nil {
				return err
			}
			changed = true
		}
	}
	if changed && s.cfg.Changed != nil {
		s.cfg.Changed(ctx, orbID)
	}
	return failed
}

func (s *Service) setGone(ctx context.Context, r db.KeptRepo) error {
	return s.st.Q.SetKeptRepoGone(ctx, db.SetKeptRepoGoneParams{ID: r.ID, GoneAt: new(s.cfg.Now().UnixMilli())})
}

// sameRepo 确认上一份里的提交还在这个仓库里；不在了（目录删掉又重新克隆过）返回 errRepoReplaced，那一份不能当成推送过或过时的。
func (s *Service) sameRepo(ctx context.Context, orbID, path string, old db.KeptRepo) error {
	k, err := s.repoMeta(old)
	if lost(err) {
		return nil // 已经解不开，留着也放不回去
	} else if err != nil {
		return err
	}
	tips := keptTips(k.Repo)
	if len(tips) == 0 {
		return nil
	}
	b, err := s.fetchPack(ctx, orbID, path, []string{}, tips, nil)
	s.blobs.drop(b)
	return replaced(err)
}

// replaced 把「之前存下的提交不在仓库里」认成 errRepoReplaced。
func replaced(err error) error {
	var oe *orbs.OrbdError
	if errors.As(err, &oe) && oe.Code == "keep_have_missing" {
		return errRepoReplaced
	}
	return err
}

type newPack struct {
	oid  *string
	blob blob
}

// keepRepo 取回一个仓库的变化并登记。全部写好之后才在一个事务里换上，途中失败时上一份不变。
func (s *Service) keepRepo(ctx context.Context, orbID string, k apigen.OrbKeepRepo, old *db.KeptRepo) (err error) {
	id := ids.New(repoPrefix)
	var packs []db.ListKeptRepoPacksRow
	var tips, bases []string // 上一份的终点，与它（连同之前各份增量）依赖的远端提交
	if old != nil {
		id = old.ID
		if packs, err = s.st.Reader().ListKeptRepoPacks(ctx, id); err != nil {
			return err
		}
		if prev, err := s.repoMeta(*old); err == nil {
			tips, bases = keptTips(prev.Repo), prev.Bases
		}
		if gone, err := s.packsGone(packs); err != nil {
			return err
		} else if gone { // 内容文件不在了：整份重新取
			tips = nil
			for i := range packs {
				packs[i].Oid = nil
			}
		}
	}
	var base, rest int64
	hasPack := false
	lfs := map[string]bool{}
	for _, p := range packs {
		switch {
		case p.Oid != nil:
			lfs[*p.Oid] = true
		case !hasPack:
			base, hasPack = p.Size, true
		default:
			rest += p.Size
		}
	}
	full := !hasPack || len(tips) == 0 || rest > max(base, rebaseMin)
	if full && len(tips) > 0 { // 整份换掉之前同样先确认
		if err := s.sameRepo(ctx, orbID, k.Path, *old); err != nil {
			return err
		}
	}
	var added []newPack
	defer func() {
		for _, p := range added {
			if err != nil {
				s.blobs.drop(p.blob)
			} else {
				s.blobs.settle(p.blob)
			}
		}
	}()
	want := keptTips(k)
	if len(want) > 0 {
		var b blob
		if !full {
			b, err = s.fetchPack(ctx, orbID, k.Path, want, tips, bases)
			err = replaced(err)
			var oe *orbs.OrbdError
			full = errors.As(err, &oe) && oe.Code == "keep_bases_gone"
		}
		if full {
			b, err = s.fetchPack(ctx, orbID, k.Path, want, nil, nil)
		}
		if err != nil {
			return err
		}
		if b.id != "" {
			added = append(added, newPack{blob: b})
		}
	}
	keepOid := map[string]bool{}
	for _, l := range k.Lfs {
		keepOid[l.Oid] = true
		if lfs[l.Oid] {
			continue
		}
		b, err := s.fetchLfs(ctx, orbID, k.Path, l)
		if err != nil {
			return err
		}
		added = append(added, newPack{oid: &l.Oid, blob: b})
	}
	if full {
		bases = nil
	}
	for _, b := range k.Bases {
		if !slices.Contains(bases, b) {
			bases = append(bases, b)
		}
	}
	raw, err := json.Marshal(keptMeta{Repo: k, Turn: s.lastTurn(ctx, orbID), Bases: bases})
	if err != nil {
		return err
	}
	meta, err := s.cfg.Box.Seal(metaAAD(id), raw)
	if err != nil {
		return err
	}
	return s.st.Tx(ctx, func(q *db.Queries) error {
		if off, err := q.KeepingCodeOff(ctx, orbID); err != nil {
			return err
		} else if off {
			return errKeepingOff
		}
		if old != nil {
			if _, err := q.GetKeptRepo(ctx, id); errors.Is(err, sql.ErrNoRows) {
				return errRepoChanged
			} else if err != nil {
				return err
			}
		}
		if err := q.UpsertKeptRepo(ctx, db.UpsertKeptRepoParams{ID: id, OrbID: orbID, Path: k.Path, Tag: k.Tag, Meta: meta, SavedAt: s.cfg.Now().UnixMilli()}); err != nil {
			return err
		}
		for _, p := range packs {
			if p.Oid != nil && !keepOid[*p.Oid] || p.Oid == nil && (full || len(want) == 0) {
				if err := q.DeleteKeptRepoPack(ctx, db.DeleteKeptRepoPackParams{RepoID: id, N: p.N}); err != nil {
					return err
				}
			}
		}
		for _, p := range added {
			if err := p.blob.insert(ctx, q); err != nil {
				return err
			}
			if err := q.AppendKeptRepoPack(ctx, db.AppendKeptRepoPackParams{RepoID: id, Oid: p.oid, BlobID: p.blob.id}); err != nil {
				return err
			}
		}
		return nil
	})
}

// fetchPack 取回 want 里 have 没有的对象；没有新对象时返回空的 blob。
func (s *Service) fetchPack(ctx context.Context, orbID, path string, want, have, bases []string) (blob, error) {
	if have == nil {
		have = []string{}
	}
	body, err := json.Marshal(apigen.OrbKeepPackRequest{Path: path, Want: want, Have: have, Bases: bases})
	if err != nil {
		return blob{}, err
	}
	resp, err := s.o.KeepRepos(ctx, orbID, http.MethodPost, "/keep/repos/pack", bytes.NewReader(body))
	if err != nil {
		return blob{}, err
	}
	defer resp.Body.Close()
	if n, err := strconv.ParseInt(resp.Header.Get(orbs.KeepSizeHeader), 10, 64); err == nil {
		if err := s.room(ctx, n, 0); err != nil {
			return blob{}, err
		}
	}
	pr := &packReader{r: resp.Body, sum: sha1.New()} //nolint:gosec
	if len(slices.Concat(want, have)[0]) == sha256.Size*2 {
		pr.sum = sha256.New()
	}
	b, err := s.blobs.put(ctx, pr)
	if err != nil {
		return blob{}, err
	}
	n := int64(pr.sum.Size())
	if err := pr.check(); err != nil {
		s.blobs.drop(b)
		return blob{}, err
	}
	if b.size == packHeader+n {
		s.blobs.drop(b)
		return blob{}, nil
	}
	return b, nil
}

// packHeader 是 pack 文件头的长度；只有文件头与校验和的 pack 里没有对象。
const packHeader = 12

// packReader 边读边核对 pack 末尾的校验和：传到一半断掉的不会当成完整的。
type packReader struct {
	r    io.Reader
	sum  hash.Hash
	tail []byte
	n    int64
}

func (p *packReader) Read(b []byte) (int, error) {
	n, err := p.r.Read(b)
	p.n += int64(n)
	p.tail = append(p.tail, b[:n]...)
	if over := len(p.tail) - p.sum.Size(); over > 0 {
		p.sum.Write(p.tail[:over])
		p.tail = append(p.tail[:0], p.tail[over:]...)
	}
	return n, err
}

func (p *packReader) check() error {
	if p.n < packHeader || !bytes.Equal(p.sum.Sum(nil), p.tail) {
		return errors.New("the pack was cut off")
	}
	return nil
}

func (s *Service) fetchLfs(ctx context.Context, orbID, path string, l apigen.KeptLfs) (blob, error) {
	resp, err := s.o.KeepRepos(ctx, orbID, http.MethodGet, "/keep/repos/lfs?"+url.Values{"path": {path}, "oid": {l.Oid}}.Encode(), nil)
	if err != nil {
		return blob{}, err
	}
	defer resp.Body.Close()
	h := sha256.New()
	b, err := s.blobs.put(ctx, io.TeeReader(resp.Body, h))
	if err == nil && hex.EncodeToString(h.Sum(nil)) != l.Oid {
		err = fmt.Errorf("LFS object %s does not match its id", l.Oid)
	}
	if err != nil {
		s.blobs.drop(b)
		return blob{}, err
	}
	return b, nil
}

// keptMeta 是一份留存的说明，加密存放：里面有提交说明、文件名与用户的话。
type keptMeta struct {
	Repo apigen.OrbKeepRepo `json:"repo"`
	Turn *apigen.KeptTurn   `json:"turn,omitempty"`
	// Bases 是现有各份 pack 依赖的、存的时候远端有的提交。
	Bases []string `json:"bases,omitempty"`
}

// lastTurn 是这台 orb 上最近的一条用户消息；读不到时不影响留存。
func (s *Service) lastTurn(ctx context.Context, orbID string) *apigen.KeptTurn {
	ths, err := s.st.Reader().ListThreadsByOrb(ctx, &orbID)
	if err != nil {
		slog.Warn("keep: 读取 orb 上的线程失败", "orb", orbID, "err", err)
		return nil
	}
	var out *apigen.KeptTurn
	var at int64
	for _, t := range ths {
		m, err := s.st.Reader().LastUserMessage(ctx, t.ID)
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			slog.Warn("keep: 读取最近一条消息失败", "thread", t.ID, "err", err)
			continue
		}
		if ts := derefInt(m.Ts); out == nil || ts > at {
			out, at = &apigen.KeptTurn{ThreadID: t.ID, Seq: m.Seq, Text: threads.Excerpt(messageText(m.Payload))}, ts
		}
	}
	return out
}

func derefInt(p *int64) int64 {
	if p == nil {
		return 0
	}
	return *p
}

// messageText 取一条消息条目的文字。
func messageText(payload []byte) string {
	var p struct {
		Message struct {
			Content json.RawMessage `json:"content"`
		} `json:"message"`
	}
	if json.Unmarshal(payload, &p) != nil {
		return ""
	}
	var text string
	if json.Unmarshal(p.Message.Content, &text) == nil {
		return text
	}
	var blocks []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	_ = json.Unmarshal(p.Message.Content, &blocks)
	for _, b := range blocks {
		if b.Type == "text" {
			text += b.Text + "\n"
		}
	}
	return text
}

// packsGone 报告有没有内容文件不在了。
func (s *Service) packsGone(packs []db.ListKeptRepoPacksRow) (bool, error) {
	for _, p := range packs {
		if !p.OnDisk {
			continue
		}
		if gone, err := s.blobs.gone(p.ID); err != nil || gone {
			return gone, err
		}
	}
	return false, nil
}

func (s *Service) repoGone(ctx context.Context, r db.KeptRepo) bool {
	packs, err := s.st.Reader().ListKeptRepoPacks(ctx, r.ID)
	if err != nil {
		return false
	}
	gone, err := s.packsGone(packs)
	return err == nil && gone
}

func (s *Service) repoMeta(r db.KeptRepo) (k keptMeta, err error) {
	raw, err := s.cfg.Box.Open(metaAAD(r.ID), r.Meta)
	if err != nil {
		return k, err
	}
	return k, json.Unmarshal(raw, &k)
}

// live 报告一份是不是跟着线程现在的环境走的：每轮更新，没有可放回的地方。
func (s *Service) live(th db.Thread, r db.KeptRepo) bool {
	return th.OrbID != nil && r.OrbID == *th.OrbID && r.GoneAt == nil
}

// Code 是线程没推送的代码：现在这台环境的，与换到新环境时留下的。
func (s *Service) Code(ctx context.Context, th db.Thread) (apigen.KeptCode, error) {
	out := apigen.KeptCode{Enabled: true, Repos: []apigen.KeptCodeRepo{}}
	q := s.st.Reader()
	if th.ProjectID != nil {
		p, err := q.GetProject(ctx, *th.ProjectID)
		if err != nil {
			return out, err
		}
		out.Enabled = p.KeepUnpushed
	}
	rows, err := q.ListThreadKeptRepos(ctx, th.ID)
	if err != nil {
		return out, err
	}
	for _, r := range rows {
		k, err := s.repoMeta(r)
		damaged := lost(err)
		if damaged { // 一份解不开不挡住其它的
			k.Repo = apigen.OrbKeepRepo{Path: r.Path, Commits: []apigen.KeptCommit{}, Changes: []apigen.KeptChange{}, Skipped: []apigen.KeptSkip{}, Refs: []apigen.KeptRef{}, Bases: []string{}, Lfs: []apigen.KeptLfs{}}
		} else if err != nil {
			return out, err
		}
		v := apigen.KeptCodeRepo{ID: r.ID, Current: s.live(th, r), SavedAt: apigen.TimestampMs(r.SavedAt), Repo: k.Repo, Turn: k.Turn}
		if r.GoneAt != nil {
			v.Gone = new(true)
		}
		packs, err := q.ListKeptRepoPacks(ctx, r.ID)
		if err != nil {
			return out, err
		}
		for _, p := range packs {
			v.Bytes += p.Size
		}
		if gone, err := s.packsGone(packs); err != nil {
			return out, err
		} else if gone || damaged {
			v.Missing = new(true)
		}
		if r.Result != nil && !v.Current {
			res, err := s.result(r)
			if err == nil {
				v.Result = &res
			} else if !lost(err) {
				return out, err
			}
		}
		out.Repos = append(out.Repos, v)
	}
	if th.OrbID == nil {
		return out, nil
	}
	p, err := q.GetKeptCodePending(ctx, *th.OrbID)
	switch {
	case err == nil:
		out.Pending = new(apigen.KeptCodePending(p.Reason))
	case !errors.Is(err, sql.ErrNoRows):
		return out, err
	case out.Enabled && s.code.busy(*th.OrbID):
		out.Pending = new(apigen.KeptCodePending(pendingSaving))
	}
	return out, nil
}

// row 取线程看得到的一份。
func (s *Service) row(ctx context.Context, threadID, id string) (db.KeptRepo, error) {
	rows, err := s.st.Reader().ListThreadKeptRepos(ctx, threadID)
	if err != nil {
		return db.KeptRepo{}, err
	}
	for _, r := range rows {
		if r.ID == id {
			return r, nil
		}
	}
	return db.KeptRepo{}, ErrNotFound
}

// DeleteCode 删掉一份。
func (s *Service) DeleteCode(ctx context.Context, threadID, id string) error {
	r, err := s.row(ctx, threadID, id)
	if err != nil {
		return err
	}
	return s.st.Q.DeleteKeptRepo(ctx, r.ID)
}

// ProjectCode 是一个项目的留存份数与字节数。
func (s *Service) ProjectCode(ctx context.Context, projectID string) (repos int, bytes int64, err error) {
	rows, err := s.st.Reader().ListProjectKeptRepos(ctx, &projectID)
	for _, r := range rows {
		bytes += r.Bytes
	}
	return len(rows), bytes, err
}

// keptListMax 是删除确认里列出的份数：每份都要读出并解开整份清单，慢盘上一份就要几十次读盘。
const keptListMax = 50

// ProjectCodeList 是「全部删除」会删掉的各份：环境里已经没有的在前，其余新存的在前。
func (s *Service) ProjectCodeList(ctx context.Context, projectID string) (apigen.KeptCodeList, error) {
	out := apigen.KeptCodeList{Items: []apigen.KeptCodeItem{}}
	q := s.st.Reader()
	all, err := q.ListProjectKeptIDs(ctx, &projectID)
	if err != nil || len(all) == 0 {
		return out, err
	}
	shown := all[:min(len(all), keptListMax)]
	out.More = len(all) - len(shown)
	var rest []string
	for _, r := range all[len(shown):] {
		if r.Away {
			rest = append(rest, r.ID)
		}
	}
	for ids := range slices.Chunk(rest, 500) {
		n, err := q.CountKeptNotBack(ctx, ids)
		if err != nil {
			return out, err
		}
		out.MoreOnlyCopy += int(n)
	}
	ids, away := make([]string, len(shown)), map[string]bool{}
	for i, r := range shown {
		ids[i], away[r.ID] = r.ID, r.Away
	}
	rows, err := q.GetKeptReposByID(ctx, ids)
	if err != nil {
		return out, err
	}
	from := make([]string, len(rows)) // 各份是哪条线程的
	var orphans []*string             // 没记下线程的，按环境找
	for i, r := range rows {
		v := apigen.KeptCodeItem{ID: r.ID, Path: r.Path, SavedAt: apigen.TimestampMs(r.SavedAt), OnlyCopy: away[r.ID] && !r.Back}
		k, err := s.repoMeta(db.KeptRepo{ID: r.ID, Meta: r.Meta})
		switch {
		case err == nil:
			v.Branch, v.CommitCount, v.ChangeCount = k.Repo.Branch, &k.Repo.CommitCount, &k.Repo.ChangeCount
		case !lost(err): // 解不开的只少了内容，照样列出来
			return out, err
		}
		if k.Turn != nil {
			from[i] = k.Turn.ThreadID
		} else {
			orphans = append(orphans, &rows[i].OrbID)
		}
		out.Items = append(out.Items, v)
	}
	if len(orphans) > 0 {
		ths, err := q.ListKeptOrbThreads(ctx, db.ListKeptOrbThreadsParams{Orbs: orphans, Left: orphans})
		if err != nil {
			return out, err
		}
		on := map[string]string{}
		for _, t := range ths {
			on[deref(t.OrbID)] = t.ID
		}
		for i, r := range rows {
			if from[i] == "" {
				from[i] = on[r.OrbID]
			}
		}
	}
	ths, err := q.ListKeptThreads(ctx, from)
	if err != nil {
		return out, err
	}
	who := map[string]*apigen.KeptCodeThread{}
	for _, t := range ths {
		who[t.ID] = &apigen.KeptCodeThread{ID: t.ID, Title: t.Title, AgentRole: t.AgentRole, ModelRole: t.ModelRole, ModelRoleAlias: t.ModelRoleAlias}
	}
	for i := range out.Items {
		out.Items[i].Thread = who[from[i]]
	}
	slices.SortStableFunc(out.Items, func(a, b apigen.KeptCodeItem) int {
		if a.OnlyCopy != b.OnlyCopy {
			if a.OnlyCopy {
				return -1
			}
			return 1
		}
		return cmp.Compare(b.SavedAt, a.SavedAt)
	})
	return out, nil
}

// DeleteProjectCode 删掉一个项目的全部留存。
func (s *Service) DeleteProjectCode(ctx context.Context, projectID string) error {
	return s.st.Tx(ctx, func(q *db.Queries) error {
		rows, err := q.ListProjectKeptRepos(ctx, &projectID)
		for _, r := range rows {
			err = errors.Join(err, q.DeleteKeptRepo(ctx, r.ID))
		}
		return err
	})
}

// RestoreCode 把一份放回线程现在的环境，note 是写给 agent 的说明（没有放回、或之前已经放回过时为空）。
func (s *Service) RestoreCode(ctx context.Context, th db.Thread, id string, mode apigen.KeptRestoreMode) (res apigen.KeptRestoreResult, note string, err error) {
	r, err := s.row(ctx, th.ID, id)
	if err != nil {
		return res, "", err
	}
	if th.OrbID == nil || s.live(th, r) {
		return res, "", ErrNotRestorable
	}
	ths, err := s.st.Reader().ListThreadsByOrb(ctx, th.OrbID)
	if err != nil {
		return res, "", err
	}
	for _, t := range ths { // 环境里任何一个 agent 在干活都不放：它可能正读写同一批文件
		if t.State != threads.StateIdle && t.State != threads.StateError {
			return res, "", ErrBusy
		}
	}
	k, err := s.repoMeta(r)
	if lost(err) {
		return res, "", ErrMissing
	} else if err != nil {
		return res, "", err
	}
	res, first, err := s.restore(ctx, r, k, *th.OrbID, mode)
	if err == nil && first {
		note = "The user put code that was not pushed back into this environment.\n- " + describe(r, k, res)
	}
	return res, note, err
}

// restore 放回一份并记下结果；失败也记，页面上看得到。已经放回过这台 orb 的直接给出当时的结果；first 表示这一次放回的。
func (s *Service) restore(ctx context.Context, r db.KeptRepo, k keptMeta, orbID string, mode apigen.KeptRestoreMode) (res apigen.KeptRestoreResult, first bool, err error) {
	if k.Repo.Problem != nil {
		return res, false, ErrNotRestorable
	}
	if deref(r.RestoredTo) == orbID && r.Result != nil {
		res, err = s.result(r)
		return res, false, err
	}
	if mode == apigen.KeptRestoreModeCompare { // 只看差异：不记结果，也没有要告诉 agent 的
		res, err = s.sendRestore(ctx, r, k.Repo, orbID, mode)
		return res, false, err
	}
	res, err = s.sendRestore(ctx, r, k.Repo, orbID, mode)
	if err != nil && ctx.Err() != nil {
		return res, false, err
	}
	kept := res
	if err != nil {
		kept = apigen.KeptRestoreResult{State: apigen.KeptRestoreResultStateFailed, Code: new(restoreCode(err)), Detail: new(err.Error())}
	}
	kept.Patch = nil // 差异在主人打开时重新算
	raw, merr := json.Marshal(kept)
	if merr != nil {
		return res, false, errors.Join(err, merr)
	}
	sealed, merr := s.cfg.Box.Seal(resultAAD(r.ID), raw)
	if merr != nil {
		return res, false, errors.Join(err, merr)
	}
	var to *string
	if kept.State == apigen.KeptRestoreResultStateRestored {
		to = &orbID
	}
	n, derr := s.st.Q.SetKeptRepoRestored(context.WithoutCancel(ctx), db.SetKeptRepoRestoredParams{ID: r.ID, OrbID: &orbID, RestoredTo: to, Result: sealed})
	if to != nil {
		s.code.mark(orbID) // 尽早给新环境存一份，不等下一轮
	}
	return res, to != nil && n > 0, errors.Join(err, derr)
}

func restoreCode(err error) string {
	var oe *orbs.OrbdError
	switch {
	case errors.Is(err, ErrMissing):
		return "kept_content_missing"
	case errors.Is(err, orbs.ErrOrbdOutdated):
		return "orbd_outdated"
	case errors.Is(err, orbs.ErrOrbNotReady):
		return "orb_unavailable"
	case errors.As(err, &oe):
		return oe.Code
	default:
		return "failed"
	}
}

func (s *Service) result(r db.KeptRepo) (res apigen.KeptRestoreResult, err error) {
	raw, err := s.cfg.Box.Open(resultAAD(r.ID), r.Result)
	if err != nil {
		return res, err
	}
	return res, json.Unmarshal(raw, &res)
}

func (s *Service) sendRestore(ctx context.Context, r db.KeptRepo, k apigen.OrbKeepRepo, orbID string, mode apigen.KeptRestoreMode) (res apigen.KeptRestoreResult, err error) {
	packs, err := s.st.Reader().ListKeptRepoPacks(ctx, r.ID)
	if err != nil {
		return res, err
	}
	if gone, err := s.packsGone(packs); err != nil {
		return res, err
	} else if gone {
		return res, ErrMissing
	}
	ctx, cancel := context.WithTimeout(ctx, restoreTimeout)
	defer cancel()
	pr, pw := io.Pipe()
	defer pr.Close()
	werr := make(chan error, 1)
	go func() {
		err := s.writeRestore(ctx, pw, r.ID, k, mode, packs)
		werr <- err
		pw.CloseWithError(err)
	}()
	resp, err := s.o.KeepRepos(ctx, orbID, http.MethodPost, "/keep/repos/restore", pr)
	if err != nil {
		_ = pr.Close()
		if lost(<-werr) { // 送到一半发现存的那份坏了
			return res, ErrMissing
		}
		return res, err
	}
	defer resp.Body.Close()
	return res, json.NewDecoder(resp.Body).Decode(&res)
}

func (s *Service) writeRestore(ctx context.Context, w io.Writer, id string, k apigen.OrbKeepRepo, mode apigen.KeptRestoreMode, packs []db.ListKeptRepoPacksRow) error {
	tw := tar.NewWriter(w)
	meta, err := json.Marshal(apigen.OrbKeepRestoreMeta{ID: id, Mode: mode, Repo: k})
	if err != nil {
		return err
	}
	if err := tw.WriteHeader(&tar.Header{Typeflag: tar.TypeReg, Name: "meta.json", Mode: 0o600, Size: int64(len(meta))}); err != nil {
		return err
	}
	if _, err := tw.Write(meta); err != nil {
		return err
	}
	for _, p := range packs {
		name := "pack/" + strconv.FormatInt(p.N, 10)
		if p.Oid != nil {
			name = "lfs/" + *p.Oid
		}
		if err := tw.WriteHeader(&tar.Header{Typeflag: tar.TypeReg, Name: name, Mode: 0o600, Size: p.Size}); err != nil {
			return err
		}
		r, err := s.blobs.open(ctx, p.ID)
		if err != nil {
			return err
		}
		_, err = io.Copy(tw, r)
		_ = r.Close()
		if err != nil {
			return err
		}
	}
	return tw.Close()
}

// CarryCode 在换到新环境、agent 启动之前，把 from 留存的代码逐个放回 to，返回写给 agent 的说明。没有冲突的直接放回；有冲突的
// 什么也不改，等主人选。放不回去的不拦着换环境，留存还在，之后可以再试。
func (s *Service) CarryCode(ctx context.Context, from, to string) (string, error) {
	rows, err := s.st.Reader().ListKeptRepos(ctx, from) // 按路径排：外层仓库在前
	if err != nil {
		return "", err
	}
	if len(rows) == 0 {
		return "", nil
	}
	pending, err := s.st.Reader().GetKeptCodePending(ctx, from)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return "", err
	}
	var b strings.Builder
	b.WriteString("Oryn kept a copy of the code that was not pushed. What happened to it here:")
	for _, r := range rows {
		if r.GoneAt != nil {
			fmt.Fprintf(&b, "\n- %q: was already removed from the previous environment, so it was not put back. The user can put it back from the thread page.", "~/"+r.Path)
			continue
		}
		k, err := s.repoMeta(r)
		if lost(err) {
			slog.Warn("keep: 没推送代码的说明解不开", "repo", r.ID, "err", err)
			fmt.Fprintf(&b, "\n- %q: the saved copy is damaged and could NOT be put back.", "~/"+r.Path)
			continue
		} else if err != nil {
			return "", err
		}
		if k.Repo.Problem != nil {
			fmt.Fprintf(&b, "\n- %q: not a git repository, so its files were not kept.", "~/"+k.Repo.Path)
			continue
		}
		res, _, err := s.restore(ctx, r, k, to, apigen.KeptRestoreModeAuto)
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		if err != nil {
			slog.Warn("keep: 没能把没推送的代码放回新环境，主人可以再试", "orb", to, "repo", r.ID, "err", err)
			fmt.Fprintf(&b, "\n- %q: could NOT be put back, or only partly. Do not assume the changes are here. The user can try again from the thread page.", "~/"+k.Repo.Path)
			continue
		}
		b.WriteString("\n- " + describe(r, k, res))
	}
	if pending.Reason != "" {
		b.WriteString("\nThe last turn before the environment was lost had not been saved, so its changes may be missing.")
	}
	return b.String(), nil
}

// 说明里的路径、分支与文件名都来自仓库，一律加引号转义：git 允许文件名带换行，不能让它在 [Oryn] 说明里另起一行。

// noteFiles 是写给 agent 的说明里至多列几个文件；全部的它自己用 git 看得到。
const noteFiles = 30

func names[T any](list []T, total int, name func(T) string) string {
	n := min(len(list), noteFiles)
	out := make([]string, 0, n)
	for _, f := range list[:n] {
		out = append(out, strconv.Quote(name(f)))
	}
	s := strings.Join(out, ", ")
	if total > n {
		s += fmt.Sprintf(" and %d more", total-n)
	}
	return s
}

// describe 是写给 agent 的一行说明：来自哪一轮，放回了什么、没放回什么。
func describe(r db.KeptRepo, m keptMeta, res apigen.KeptRestoreResult) string {
	var b strings.Builder
	k := m.Repo
	what := fmt.Sprintf("%d unpushed commit(s) and %d uncommitted file(s), saved at %s", k.CommitCount, k.ChangeCount, time.UnixMilli(r.SavedAt).UTC().Format(time.RFC3339))
	if m.Turn != nil && m.Turn.Text != "" {
		what += fmt.Sprintf(" after the turn that started with %q", m.Turn.Text)
	}
	if res.State == apigen.KeptRestoreResultStateChoose {
		why := map[apigen.KeptRestoreResultReason]string{
			apigen.Dirty: "the working tree here already has changes", apigen.RemoteAhead: "the remote branch has new commits",
			apigen.Diverged: "both sides have new commits", apigen.Collision: "it would overwrite ignored files here",
		}[*res.Reason]
		fmt.Fprintf(&b, "%q: NOT put back because %s. The copy (%s) is available as the refs refs/oryn/kept/%s/head and refs/oryn/kept/%s/snapshot; the user decides what to do with it.", "~/"+k.Path, why, what, r.ID, r.ID)
		return b.String()
	}
	fmt.Fprintf(&b, "%q: put back %s", "~/"+k.Path, what)
	if res.Branch != nil {
		fmt.Fprintf(&b, ", on branch %q", *res.Branch)
	}
	b.WriteString(".")
	if len(res.Changes) > 0 {
		b.WriteString(" Files: " + names(res.Changes, max(derefN(res.ChangeCount), len(res.Changes)), func(c apigen.KeptChange) string { return c.Path }) + ".")
	}
	if len(res.Created) > 0 {
		b.WriteString(" Also created: " + names(res.Created, len(res.Created), func(s string) string { return s }) + ".")
	}
	if k.Operation != nil {
		fmt.Fprintf(&b, " A %s was in progress; its files are back but the %s itself is not.", *k.Operation, *k.Operation)
	}
	if k.SkippedCount > 0 {
		b.WriteString(" Not kept (ignored or unreadable): " + names(k.Skipped, k.SkippedCount, func(f apigen.KeptSkip) string { return f.Path }) + ".")
	}
	return b.String()
}

func derefN(p *int) int {
	if p == nil {
		return 0
	}
	return *p
}

func deref(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}
