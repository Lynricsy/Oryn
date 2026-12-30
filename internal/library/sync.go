package library

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"slices"
	"sync"
	"time"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/ids"
	"github.com/Lynricsy/Oryn/internal/link"
	"github.com/Lynricsy/Oryn/internal/orbs"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

// 文件库与 orb 之间的字节搬运（M13 计划 4.3 / 4.4 / 4.6）：
//   - 同步：把助手可读的文件（共享文件与属于某个对话的文件）按 SandboxPath 写进协调宿主沙箱的 ~/library/，
//     先发 library.sync 清单（宿主删掉清单外的一切并回报缺失），再为每个缺失文件开一条 library 流推送字节；
//   - 取回：对 orb 发 library.fetch{id, path}，orbd 另开一条流头带同一 id 的 library 流回传字节——助手的 save_file
//     从协调宿主的 ~/library/out/ 取，orb 内 `oryn library put` 从发起请求的 orb 取。

const (
	// pushTimeout 是推送一个文件（含等应答行）的上限。
	pushTimeout = 10 * time.Minute
	// fetchStreamWait 是 library.fetch 应答之后等字节流到达的上限（orbd 先开流再应答，正常已到）。
	fetchStreamWait = 30 * time.Second
	// syncDebounce 合并突发的变化（例如一次上传多个文件）。
	syncDebounce = 200 * time.Millisecond
	// replyMax 是同步流应答行的上限。
	replyMax = 4 << 10
	// syncRunTimeout 是一轮同步（清单 + 推送缺失文件）的上限；同步脱离调用方运行，以它为准。
	syncRunTimeout = 30 * time.Minute
)

// ErrHostUnavailable 表示目标 orb 当前没有可用的 link。
var ErrHostUnavailable = errors.New("library: orb is not connected")

// HostLinks 是同步与取回需要的 orb link 能力（*orbs.Service 实现）。
type HostLinks interface {
	Ctl(orbID string) (*link.Ctl, bool)
	HasFeature(orbID, feature string) bool
	OpenStream(ctx context.Context, orbID, feature string, h link.StreamHeader) (*link.Stream, error)
	HandleStream(t string, fn orbs.StreamFunc)
}

// Syncer 把文件库同步进协调宿主，并从 orb 取回文件。
type Syncer struct {
	lib   *Service
	links HostLinks
	kick  chan struct{}
	retry chan struct{}

	// smu 保护 hosts 和 failures：每个宿主一条同步，见 Sync。
	smu      sync.Mutex
	hosts    map[string]*hostSync
	failures map[string]string // 上次告警，跨轮次保留，恢复时删除；空键表示查询协调宿主失败
	// runSync 执行一轮同步（默认 syncOnce，测试可注入）。
	runSync func(ctx context.Context, orbID string) error
	// afterManifest 是用例的暂停点：取了清单、还没发给宿主。
	afterManifest func()

	fmu     sync.Mutex
	fetches map[string]*fetchWait
}

// fetchWait 是一次在途的 library.fetch：只接受目标 orb 为它打开的流。
type fetchWait struct {
	orbID string
	ch    chan fetched
}

// fetched 是到达的字节流；读完后关闭 done，流处理器随即返回（流随之关闭）。
type fetched struct {
	st   *link.Stream
	done chan struct{}
}

// NewSyncer 创建同步器：向 links 注册 library 流的处理器，并让 lib 在文件变化时请求同步。须在 orb 接受 link 之前调用。
func NewSyncer(lib *Service, links HostLinks) *Syncer {
	y := &Syncer{lib: lib, links: links, kick: make(chan struct{}, 1), retry: make(chan struct{}, 1), fetches: map[string]*fetchWait{}, hosts: map[string]*hostSync{}}
	y.runSync = y.syncOnce
	y.failures = make(map[string]string)
	links.HandleStream(link.StreamLibrary, y.onStream)
	lib.onChange = y.Trigger
	lib.onRevoke = y.revoke
	return y
}

// Trigger 请求一次后台同步（Run 执行）。
func (y *Syncer) Trigger() {
	select {
	case y.kick <- struct{}{}:
	default:
	}
}

// 收回文件时中止旧清单，不等长文件传输结束。协调宿主一次只有一台。
func (y *Syncer) revoke() {
	y.smu.Lock()
	for _, h := range y.hosts {
		if h.cancel != nil {
			h.cancel()
		}
	}
	y.smu.Unlock()
	y.Trigger()
}

// 后台和同步调用共用一个重试信号。即使发消息的一方已经超时，后台仍会收到最终失败。
func (y *Syncer) retryLater() {
	select {
	case y.retry <- struct{}{}:
	default:
	}
}

// 每轮只在结果变化时记录，调用方超时退出不影响失败告警和恢复通知。
func (y *Syncer) report(orbID string, err error) {
	var msg string
	if err != nil {
		msg = err.Error()
	}
	y.smu.Lock()
	prev, failed := y.failures[orbID]
	if failed == (err != nil) && prev == msg {
		y.smu.Unlock()
		return
	}
	if err == nil {
		delete(y.failures, orbID)
	} else {
		y.failures[orbID] = msg
	}
	y.smu.Unlock()
	if err == nil {
		slog.Info("library: 文件库同步恢复", "orb", orbID)
	} else {
		slog.Warn("library: 同步文件库到协调宿主失败，将重试", "orb", orbID, "err", msg)
	}
}

// Run 启动时按库中当前状态补一轮。新变化不等退避；重试总是重新查归属，不重放旧清单。
func (y *Syncer) Run(ctx context.Context) {
	y.Trigger()
	const first = time.Second
	delay := first
	for ctx.Err() == nil {
		select {
		case <-ctx.Done():
			return
		case <-y.kick:
			select {
			case <-ctx.Done():
				return
			case <-time.After(syncDebounce):
			}
		case <-y.retry:
			select {
			case <-ctx.Done():
				return
			case <-y.kick:
			case <-time.After(delay):
				delay = min(2*delay, 30*time.Second)
			}
		}
		orb, err := y.lib.st.Q.GetCoordinatorOrb(ctx)
		if ctx.Err() != nil {
			return
		}
		if errors.Is(err, sql.ErrNoRows) {
			// 尚未创建协调宿主，首次启动 agent 时一定会同步。
			continue
		}
		y.report("", err)
		if err != nil || !y.links.HasFeature(orb.ID, orbs.FeatureLibrary) {
			y.retryLater()
			continue
		}
		if y.Sync(ctx, orb.ID) == nil {
			delay = first
		}
	}
}

// 与 list_files 一样，只同步已发送或已入库的文件。打码后不可发送的副本随这次同步删掉。
func (y *Syncer) manifest(ctx context.Context) (files []File, withheld []string, err error) {
	all, err := y.lib.List(ctx, Filter{})
	if err != nil {
		return nil, nil, err
	}
	withheld, err = y.lib.st.Q.ListWithheldLibraryFiles(ctx)
	if err != nil {
		return nil, nil, err
	}
	out := all[:0]
	for _, f := range all {
		if (f.Scope == ScopeShared || f.ThreadID != "") && !slices.Contains(withheld, f.ID) {
			out = append(out, f)
		}
	}
	return out, withheld, nil
}

// hostSync 是一个宿主的同步状态（Syncer.smu 保护）：请求按编号合并，同一时刻只有一轮在跑。
type hostSync struct {
	running bool
	cancel  context.CancelFunc
	// reqGen 是最新请求的编号，doneGen 是最近一轮完成时覆盖到的请求编号；err 是那一轮的结果。
	reqGen, doneGen uint64
	err             error
	// done 在每轮完成时关闭并换新。
	done chan struct{}
}

// Sync 把文件库同步进 orbID（协调宿主）：发 library.sync 清单，再逐个推送缺失的文件，等到覆盖本次请求的那一轮结束。
// 宿主没有已 hello 的 link 或不支持文件库（旧版 orbd）时什么也不做。
//
// 每个宿主同一时刻只有一轮同步，它脱离调用方运行（上限 syncRunTimeout）：轮次进行中到达的请求合并成下一轮
// （下一轮读取最新清单，覆盖它们全部），调用方 ctx 结束只撤销自己的等待。以前每个调用方各自持锁跑一轮、超时即放锁，
// 而宿主那边的全树核对并没有停，下一轮的清单再叠上去。
func (y *Syncer) Sync(ctx context.Context, orbID string) error {
	if orbID == "" {
		return nil
	}
	if !y.links.HasFeature(orbID, orbs.FeatureLibrary) {
		y.retryLater()
		return nil
	}
	y.smu.Lock()
	h := y.hosts[orbID]
	if h == nil {
		h = &hostSync{done: make(chan struct{})}
		y.hosts[orbID] = h
	}
	h.reqGen++
	gen := h.reqGen
	if !h.running {
		h.running = true
		go y.runHost(orbID, h)
	}
	for h.doneGen < gen {
		ch := h.done
		y.smu.Unlock()
		select {
		case <-ch:
		case <-ctx.Done():
			return ctx.Err()
		}
		y.smu.Lock()
	}
	err := h.err
	y.smu.Unlock()
	return err
}

// runHost 一轮接一轮地同步 orbID，直到没有未覆盖的请求。
func (y *Syncer) runHost(orbID string, h *hostSync) {
	for {
		y.smu.Lock()
		if h.doneGen >= h.reqGen {
			h.running = false
			if y.hosts[orbID] == h {
				delete(y.hosts, orbID)
			}
			y.smu.Unlock()
			return
		}
		gen := h.reqGen
		ctx, cancel := context.WithTimeout(context.Background(), syncRunTimeout)
		h.cancel = cancel
		y.smu.Unlock()
		err := y.runSync(ctx, orbID)
		// 主动收回文件取消旧轮次，不算故障，也不能据此宣告上次故障恢复。
		if ctx.Err() != context.Canceled {
			y.report(orbID, err)
		}
		cancel()
		if err != nil {
			y.retryLater()
		}
		y.smu.Lock()
		h.cancel = nil
		h.doneGen, h.err = gen, err
		close(h.done)
		h.done = make(chan struct{})
		y.smu.Unlock()
	}
}

// syncOnce 是一轮同步：读取当前清单发给宿主，再推送它回报缺失的文件。清单里的文件在途中变成不可发送的，按新清单再来一遍删掉它。
func (y *Syncer) syncOnce(ctx context.Context, orbID string) error {
	ctl, ok := y.links.Ctl(orbID)
	if !ok {
		return ErrHostUnavailable
	}
	for {
		files, withheld, err := y.manifest(ctx)
		if err != nil {
			return err
		}
		err = y.syncFiles(ctx, ctl, orbID, files, withheld)
		now, werr := y.lib.st.Q.ListWithheldLibraryFiles(ctx)
		if werr != nil {
			return errors.Join(err, werr)
		}
		if ctx.Err() != nil || !slices.ContainsFunc(files, func(f File) bool { return slices.Contains(now, f.ID) }) {
			return err
		}
		if err != nil {
			slog.Debug("library: 同步途中有文件变成不可发送，重新同步", "orb", orbID, "err", err)
			if _, ok := y.links.Ctl(orbID); !ok {
				return err
			}
			select {
			case <-ctx.Done():
				return err
			case <-time.After(syncDebounce):
			}
		}
	}
}

// syncFiles 把宿主上的文件变成 files；withheld 是清单以外、不可发送的，宿主答复之后才记成已删除。
func (y *Syncer) syncFiles(ctx context.Context, ctl *link.Ctl, orbID string, files []File, withheld []string) error {
	if y.afterManifest != nil {
		y.afterManifest()
	}
	// 这份清单要写回宿主的不再算已删除。按清单而不是此刻的记录判断：取了清单之后又打码的，宿主上可能还有
	gone, err := y.lib.st.Q.ListHostCopies(ctx, orbID)
	if err != nil {
		return err
	}
	for _, id := range gone {
		if slices.Contains(withheld, id) {
			continue
		}
		if err := y.lib.st.Q.DeleteHostCopy(ctx, db.DeleteHostCopyParams{OrbID: orbID, Ref: id}); err != nil {
			return err
		}
	}
	byPath := make(map[string]File, len(files))
	params := apigen.LinkCtlLibrarySyncParams{Files: make([]apigen.LinkCtlLibrarySyncFile, 0, len(files))}
	for _, f := range files {
		p := SandboxPath(f)
		byPath[p] = f
		params.Files = append(params.Files, apigen.LinkCtlLibrarySyncFile{Path: p, Size: f.Size, Sha256: f.Sha256})
	}
	var res apigen.LinkCtlLibrarySyncResult
	if err := ctl.Call(ctx, string(apigen.MethodLibrarySync), params, &res); err != nil {
		return fmt.Errorf("library.sync: %w", err)
	}
	for _, id := range withheld { // 宿主答复之前已经删掉清单以外的
		if err := y.lib.st.Q.SetHostCopyState(ctx, db.SetHostCopyStateParams{OrbID: orbID, Ref: id, State: 2}); err != nil {
			return err
		}
	}
	var errs []error
	for _, p := range res.Missing {
		if err := ctx.Err(); err != nil {
			return err
		}
		f, ok := byPath[p]
		if !ok {
			continue
		}
		if held, err := y.lib.st.Q.ListWithheldAmong(ctx, []string{f.ID}); err != nil || len(held) > 0 {
			errs = append(errs, err) // 取了清单之后又打了码：不再写过去
			continue
		}
		if err := y.push(ctx, orbID, f); err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", f.ID, err))
		}
	}
	return errors.Join(errs...)
}

// push 经一条 library 流把 f 的字节推给宿主，并等它的应答行。
func (y *Syncer) push(ctx context.Context, orbID string, f File) error {
	rc, row, err := y.lib.Open(ctx, f.ID)
	if errors.Is(err, ErrNotFound) && row.ID == "" {
		// 清单之后记录已删除。记录仍在但磁盘文件丢失时必须报错并重试。
		return nil
	}
	if err != nil {
		return err
	}
	defer rc.Close()
	pctx, cancel := context.WithTimeout(ctx, pushTimeout)
	defer cancel()
	st, err := y.links.OpenStream(pctx, orbID, orbs.FeatureLibrary, link.StreamHeader{
		T: link.StreamLibrary, Path: SandboxPath(f), Size: f.Size, SHA256: f.Sha256,
	})
	if err != nil {
		return err
	}
	defer st.Close()
	stop := context.AfterFunc(pctx, func() { _ = st.Close() })
	defer stop()
	if _, err := io.CopyN(st, rc, f.Size); err != nil {
		return err
	}
	line, err := st.ReadLine(replyMax)
	if err != nil {
		return fmt.Errorf("read reply: %w", err)
	}
	var rep apigen.LinkLibraryReply
	if err := json.Unmarshal(line, &rep); err != nil {
		return fmt.Errorf("invalid reply: %w", err)
	}
	if !rep.Ok {
		code, msg := "failed", ""
		if rep.Code != nil {
			code = *rep.Code
		}
		if rep.Message != nil {
			msg = *rep.Message
		}
		return &link.CtlError{Code: code, Message: msg}
	}
	return nil
}

// Fetch 按发起调用的对话取回产物，不把模型提供的路径当成归属证明。
func (y *Syncer) Fetch(ctx context.Context, orbID, threadID, path string) (io.ReadCloser, int64, error) {
	if threadID == "" || !y.links.HasFeature(orbID, "conversation-output") {
		return nil, 0, ErrHostUnavailable
	}
	return y.fetch(ctx, orbID, apigen.LinkCtlLibraryFetchParams{ThreadID: &threadID, Path: path}, MaxBytes)
}

// FetchLimit 让 orbID 经 library.fetch 回传 path 的字节；大于 max 字节时报 ErrTooLarge。返回的读取器恰好给出 size 字节
// （流提前结束时报 io.ErrUnexpectedEOF），调用方必须关闭。orbd 拒绝时返回其 *link.CtlError（invalid_params、not_found…）。
func (y *Syncer) FetchLimit(ctx context.Context, orbID, path string, max int64) (io.ReadCloser, int64, error) {
	return y.fetch(ctx, orbID, apigen.LinkCtlLibraryFetchParams{Path: path}, max)
}

func (y *Syncer) fetch(ctx context.Context, orbID string, params apigen.LinkCtlLibraryFetchParams, max int64) (io.ReadCloser, int64, error) {
	ctl, ok := y.links.Ctl(orbID)
	if !ok {
		return nil, 0, ErrHostUnavailable
	}
	id := ids.New("lfx")
	w := &fetchWait{orbID: orbID, ch: make(chan fetched, 1)}
	y.fmu.Lock()
	y.fetches[id] = w
	y.fmu.Unlock()
	defer func() {
		// 流在这次调用放弃之后才到（或已到、但没交给调用方）：放行它的处理器。onStream 在 fmu 下交付，
		// 这里删掉登记之后不会再有新的交付。
		y.fmu.Lock()
		delete(y.fetches, id)
		y.fmu.Unlock()
		select {
		case f := <-w.ch:
			close(f.done)
		default:
		}
	}()
	var res apigen.LinkCtlLibraryFetchResult
	params.ID = id
	if err := ctl.Call(ctx, string(apigen.MethodLibraryFetch), params, &res); err != nil {
		return nil, 0, err
	}
	timer := time.NewTimer(fetchStreamWait)
	defer timer.Stop()
	select {
	case f := <-w.ch:
		r := &fetchReader{f: f, r: io.LimitReader(f.st, res.Size), want: res.Size}
		if res.Size > max || f.st.Header.Size != res.Size {
			_ = r.Close()
			if res.Size > max {
				return nil, 0, ErrTooLarge
			}
			return nil, 0, fmt.Errorf("library: stream size %d does not match %d", f.st.Header.Size, res.Size)
		}
		return r, res.Size, nil
	case <-timer.C:
		return nil, 0, errors.New("library: the orb did not send the file")
	case <-ctx.Done():
		return nil, 0, ctx.Err()
	}
}

// PutFrom 从 orbID 取回 path（Fetch）并以 p 存入文件库（p.R 被忽略）；字节不足时不留记录。
func (y *Syncer) PutFrom(ctx context.Context, orbID, path string, p PutParams) (File, error) {
	var rc io.ReadCloser
	var size int64
	var err error
	if p.Source == SourceOrb {
		rc, size, err = y.FetchLimit(ctx, orbID, path, MaxBytes)
	} else {
		rc, size, err = y.Fetch(ctx, orbID, p.ThreadID, path)
	}
	if err != nil {
		return File{}, err
	}
	defer rc.Close()
	p.R = rc
	f, err := y.lib.Put(ctx, p)
	if err != nil {
		return File{}, err
	}
	if f.Size != size {
		_ = y.lib.Delete(ctx, f.ID)
		return File{}, fmt.Errorf("library: received %d of %d bytes", f.Size, size)
	}
	return f, nil
}

// onStream 接收 orbd 打开的 library 流：只交给本服务向该 orb 发出、仍在等待的 library.fetch，其余直接关闭。
// 交出后等读取方读完（或放弃）才返回——返回时流被关闭。
func (y *Syncer) onStream(ctx context.Context, orbID string, h link.StreamHeader, st *link.Stream) {
	done := make(chan struct{})
	y.fmu.Lock()
	w := y.fetches[h.ID]
	if w != nil && w.orbID == orbID {
		delete(y.fetches, h.ID)
		w.ch <- fetched{st: st, done: done} // 容量 1、每个登记只交付一次：不阻塞
	} else {
		w = nil
	}
	y.fmu.Unlock()
	if w == nil {
		slog.Warn("library: 未请求的 library 流，关闭", "orb", orbID, "id", h.ID)
		return
	}
	select {
	case <-done:
	case <-ctx.Done():
	}
}

// fetchReader 是取回的字节：读满 want 字节后 EOF，不足则 io.ErrUnexpectedEOF。
type fetchReader struct {
	f    fetched
	r    io.Reader
	want int64
	got  int64
	once sync.Once
}

func (r *fetchReader) Read(p []byte) (int, error) {
	n, err := r.r.Read(p)
	r.got += int64(n)
	if errors.Is(err, io.EOF) && r.got < r.want {
		err = io.ErrUnexpectedEOF
	}
	return n, err
}

func (r *fetchReader) Close() error {
	r.once.Do(func() { close(r.f.done) })
	return nil
}
