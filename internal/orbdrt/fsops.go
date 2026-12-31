package orbdrt

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/google/uuid"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/link"
)

var sha256Re = regexp.MustCompile(`^[0-9a-f]{64}$`)

// 协调档只认 XDG 下的图片目录，不经回退链接。先固定目录，后续操作不受同名目录被替换影响。
func (r *Runtime) openBlobDir() (*os.Root, error) {
	if !r.cfg.Coordinator {
		d := filepath.Join(r.ompAgentDir(), "blobs")
		if err := os.MkdirAll(d, 0700); err != nil {
			return nil, err
		}
		return os.OpenRoot(d)
	}
	base, err := os.OpenRoot(r.coordState())
	if err != nil {
		return nil, err
	}
	defer base.Close()
	info, err := base.Lstat("blobs")
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		return nil, errEmbedNotFile
	}
	dir, err := base.OpenRoot("blobs")
	if err != nil {
		return nil, err
	}
	got, err := dir.Stat(".")
	if err != nil || !os.SameFile(info, got) {
		dir.Close()
		return nil, errEmbedNotFile
	}
	return dir, nil
}

func (r *Runtime) openBlob(sha string) (*os.File, error) {
	if !r.cfg.Coordinator {
		return os.Open(filepath.Join(r.ompAgentDir(), "blobs", sha))
	}
	dir, err := r.openBlobDir()
	if err != nil {
		return nil, err
	}
	defer dir.Close()
	fi, err := dir.Lstat(sha)
	if err != nil {
		return nil, err
	}
	if !fi.Mode().IsRegular() {
		return nil, os.ErrNotExist
	}
	return dir.OpenFile(sha, os.O_RDONLY|syscall.O_NONBLOCK, 0)
}

// blobFetch 找到图片后在同一 link 上另开 blob 流发送原始字节。
func (r *Runtime) blobFetch(ctx context.Context, c *conn, p apigen.LinkCtlBlobFetchParams) (apigen.LinkCtlBlobFetchResult, error) {
	if !sha256Re.MatchString(p.Sha256) {
		return apigen.LinkCtlBlobFetchResult{}, ctlErr(link.CodeInvalidParams, "invalid sha256")
	}
	f, err := r.openBlob(p.Sha256)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return apigen.LinkCtlBlobFetchResult{Found: false}, nil
		}
		return apigen.LinkCtlBlobFetchResult{}, ctlErr("failed", "%v", err)
	}
	fi, err := f.Stat()
	if err != nil || !fi.Mode().IsRegular() {
		f.Close()
		return apigen.LinkCtlBlobFetchResult{Found: false}, nil
	}
	octx, cancel := context.WithTimeout(ctx, 10*time.Second)
	st, err := c.sess.Open(octx, link.StreamHeader{T: link.StreamBlob, SHA256: p.Sha256, Size: fi.Size()})
	cancel()
	if err != nil {
		f.Close()
		return apigen.LinkCtlBlobFetchResult{}, ctlErr("failed", "open blob stream: %v", err)
	}
	go func() {
		defer f.Close()
		defer st.Close()
		if _, err := io.CopyN(st, f, fi.Size()); err != nil {
			r.log.Warn("blob stream failed", "sha256", p.Sha256, "err", err)
		}
	}()
	return apigen.LinkCtlBlobFetchResult{Found: true}, nil
}

// fs.copyTree 的资源边界：复制在 orbd 内按目标单飞、有服务端截止时间、可取消，写进暂存目录完成后才原子发布。
// 以前它不接 ctx：控制面的 RPC 超时或断链后旧复制仍在写盘，重连后控制面再发一份，两份同时读同一棵树、写同一目标。
const (
	// copyTreeMaxDuration 是一次复制在 orbd 内的总时限，与调用方无关（调用方离开后也不会无限跑下去）。
	copyTreeMaxDuration = 30 * time.Minute
	// copyTreeLinger 是最后一个等待者离开（调用方超时、取消或断链）后在途复制还保留的时长：控制面重连后的重试在这段
	// 时间里加入它，不用从头再复制；过了仍没人等就取消并丢弃暂存目录。
	copyTreeLinger = 2 * time.Minute
	// copyChunk 是复制单个文件时两次取消检查之间的字节数（io.CopyN 对 *os.File 仍走 copy_file_range）。
	copyChunk = 8 << 20
	// walkBatch 是分批遍历时每次 ReadDir 读入的目录项数：超宽目录也不会一次读进内存，每批之间检查取消。
	walkBatch = 256
	// walkMaxDepth 是分批遍历的最大目录深度（防止病态的深层嵌套耗尽文件描述符与栈）。
	walkMaxDepth = 256
)

// fsCopyTree 把 from（文件或目录）复制为 to；两端都必须在 $HOME 之下。to 已存在时整体替换（同类型），
// 不再与旧内容合并：控制面只用它把源线程会话目录复制成新线程的会话目录，目标里若有东西也只会是上一次中断的复制。
// ctx 是这次请求的 ctx（调用方放弃或断链时取消），复制本身见 treeCopier。
func (r *Runtime) fsCopyTree(ctx context.Context, from, to string) (apigen.LinkCtlOkResult, error) {
	src, dst, err := r.fsPair(from, to)
	if err != nil {
		return apigen.LinkCtlOkResult{}, err
	}
	if err := r.copies.do(r.ctx, ctx, src, dst); err != nil {
		var ce *link.CtlError
		if errors.As(err, &ce) {
			return apigen.LinkCtlOkResult{}, ce
		}
		return apigen.LinkCtlOkResult{}, ctlErr("failed", "copy: %v", err)
	}
	return apigen.LinkCtlOkResult{Ok: true}, nil
}

// fsMove 移动 from 到 to。from 是文件且 to 是已存在目录时移入该目录；
// 移动会话文件 `X.jsonl` 时同名产物目录 `X/` 随之移动。跨文件系统时退化为复制（随 ctx 取消）再删除源。
func (r *Runtime) fsMove(ctx context.Context, p apigen.LinkCtlFsMoveParams) (apigen.LinkCtlOkResult, error) {
	src, dst, err := r.fsPair(p.From, p.To)
	if err != nil {
		return apigen.LinkCtlOkResult{}, err
	}
	sfi, err := os.Lstat(src)
	if err != nil {
		return apigen.LinkCtlOkResult{}, ctlErr("not_found", "%v", err)
	}
	if dfi, err := os.Stat(dst); err == nil && dfi.IsDir() && !sfi.IsDir() {
		dst = filepath.Join(dst, filepath.Base(src))
	}
	if err := movePathCtx(ctx, src, dst); err != nil {
		return apigen.LinkCtlOkResult{}, ctlErr("failed", "move: %v", err)
	}
	if !sfi.IsDir() && strings.HasSuffix(src, ".jsonl") && strings.HasSuffix(dst, ".jsonl") {
		art := strings.TrimSuffix(src, ".jsonl")
		if fi, err := os.Stat(art); err == nil && fi.IsDir() {
			if err := movePathCtx(ctx, art, strings.TrimSuffix(dst, ".jsonl")); err != nil {
				return apigen.LinkCtlOkResult{}, ctlErr("failed", "move artifacts: %v", err)
			}
		}
	}
	if p.SessionID != nil {
		if err := setSessionID(dst, *p.SessionID); err != nil {
			// 文件已经移好，能用；只是新 agent 会另存一份
			r.log.Warn("set moved session id failed", "path", dst, "err", err)
		}
	}
	return apigen.LinkCtlOkResult{Ok: true}, nil
}

// setSessionID 就地换掉会话文件头里的会话 id（两者都是标准写法的 UUID，一样长）。会话头是第一行，或紧跟在标题行之后。
func setSessionID(path, id string) error {
	if len(id) != 36 || uuid.Validate(id) != nil {
		return fmt.Errorf("invalid session id %q", id)
	}
	f, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		return err
	}
	defer f.Close()
	br := bufio.NewReader(io.LimitReader(f, 1<<20))
	at := 0
	for range 2 {
		line, err := br.ReadBytes('\n')
		if err != nil {
			return fmt.Errorf("no session header: %w", err)
		}
		var h struct{ Type, ID string }
		if json.Unmarshal(line, &h) == nil && h.Type == "session" {
			i := bytes.Index(line, []byte(`"`+h.ID+`"`))
			if len(h.ID) != len(id) || i < 0 {
				return fmt.Errorf("unexpected session id %q", h.ID)
			}
			if _, err := f.WriteAt([]byte(id), int64(at+i+1)); err != nil {
				return err
			}
			return f.Sync()
		}
		at += len(line)
	}
	return errors.New("no session header")
}

// fsPair 校验 fs.copyTree / fs.move 的两端：orb 形态须在 $HOME 之下，runner 形态须在 $HOME/.oryn/threads 之下
// （控制面只用它们搬会话文件，用户机器上的其它文件不归它动）。
func (r *Runtime) fsPair(from, to string) (string, string, error) {
	check := r.safePath
	if r.runner != nil {
		check = r.underThreads
	}
	src, err := check(from)
	if err != nil {
		return "", "", ctlErr(link.CodeInvalidParams, "from: %v", err)
	}
	dst, err := check(to)
	if err != nil {
		return "", "", ctlErr(link.CodeInvalidParams, "to: %v", err)
	}
	if _, err := os.Lstat(src); err != nil {
		return "", "", ctlErr("not_found", "%v", err)
	}
	if rel, err := filepath.Rel(src, dst); err == nil && (rel == "." || !strings.HasPrefix(rel, "..")) {
		return "", "", ctlErr(link.CodeInvalidParams, "destination inside source")
	}
	return src, dst, nil
}

// movePath 是不可取消的 movePathCtx（本机 API 的移动）。
func movePath(src, dst string) error { return movePathCtx(context.Background(), src, dst) }

// movePathCtx 把 src 改名为 dst；跨文件系统时复制（随 ctx 取消，见 copyTreeStaged）后删除 src。
func movePathCtx(ctx context.Context, src, dst string) error {
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	err := os.Rename(src, dst)
	if errors.Is(err, syscall.EXDEV) {
		if err := copyTreeStaged(ctx, src, dst); err != nil {
			return err
		}
		return os.RemoveAll(src)
	}
	return err
}

// treeCopier 让 fs.copyTree 按目标路径在 orbd 进程内单飞（零值可用）。复制脱离单次请求运行：
// 同一目标的请求（包括控制面重连后从新 link 发来的重试）加入在途复制、等同一个结果；
// 全部等待者离开后再等 linger，仍没人来才取消；无论有没有人等，复制都不超过 maxDur。
type treeCopier struct {
	mu      sync.Mutex
	flights map[string]*copyFlight

	// 以下零值取默认（copyTreeStaged、copyTreeLinger、copyTreeMaxDuration），测试可注入。
	run    func(ctx context.Context, src, dst string) error
	linger time.Duration
	maxDur time.Duration
}

// copyFlight 是一次在途复制。err 在 done 关闭之前写入。
type copyFlight struct {
	src     string
	done    chan struct{}
	err     error
	waiters int
	cancel  context.CancelFunc
	idle    *time.Timer // 等待者归零后的取消定时器
}

// do 复制 src 到 dst（见 copyTreeStaged），等它结束或 ctx 结束；base 是复制本身的寿命（运行时 ctx）。
// 同一目标已有来自另一个源的在途复制时报 busy，不排队。
func (tc *treeCopier) do(base, ctx context.Context, src, dst string) error {
	tc.mu.Lock()
	if tc.flights == nil {
		tc.flights = map[string]*copyFlight{}
	}
	fl := tc.flights[dst]
	if fl != nil && fl.src != src {
		tc.mu.Unlock()
		return ctlErr(link.CodeBusy, "another copy into %s is in progress", dst)
	}
	if fl == nil {
		run, maxDur := tc.run, tc.maxDur
		if run == nil {
			run = copyTreeStaged
		}
		if maxDur <= 0 {
			maxDur = copyTreeMaxDuration
		}
		octx, cancel := context.WithTimeout(base, maxDur)
		fl = &copyFlight{src: src, done: make(chan struct{}), cancel: cancel}
		tc.flights[dst] = fl
		go func() {
			err := run(octx, src, dst)
			cancel()
			tc.mu.Lock()
			if fl.idle != nil {
				fl.idle.Stop()
			}
			delete(tc.flights, dst)
			fl.err = err
			tc.mu.Unlock()
			close(fl.done)
		}()
	}
	fl.waiters++
	if fl.idle != nil {
		fl.idle.Stop()
		fl.idle = nil
	}
	tc.mu.Unlock()

	select {
	case <-fl.done:
		return fl.err
	case <-ctx.Done():
	}
	linger := tc.linger
	if linger <= 0 {
		linger = copyTreeLinger
	}
	tc.mu.Lock()
	fl.waiters--
	if fl.waiters == 0 && tc.flights[dst] == fl {
		fl.idle = time.AfterFunc(linger, func() {
			// 定时器触发与新等待者加入可能交错：以触发时的等待者数为准。
			tc.mu.Lock()
			idle := fl.waiters == 0
			tc.mu.Unlock()
			if idle {
				fl.cancel()
			}
		})
	}
	tc.mu.Unlock()
	return ctx.Err()
}

// copyTreeStaged 把 src 复制进 dst 旁的暂存目录，完成后原子发布为 dst（已存在时整体替换）。取消或出错时删除暂存目录，
// dst 保持原样——不会留下半份目标。dst 与 src 类型不同（目录 / 非目录）时报错。
func copyTreeStaged(ctx context.Context, src, dst string) error {
	sfi, err := os.Lstat(src)
	if err != nil {
		return err
	}
	if dfi, err := os.Lstat(dst); err == nil && dfi.IsDir() != sfi.IsDir() {
		return fmt.Errorf("%s already exists with a different type", dst)
	}
	parent := filepath.Dir(dst)
	if err := os.MkdirAll(parent, 0o755); err != nil {
		return err
	}
	prefix := "." + filepath.Base(dst) + ".copy-"
	// 同一目标在本进程内单飞，此时的同名暂存目录只能是崩溃或被杀的旧复制留下的。
	if err := removeStaging(ctx, parent, prefix); err != nil {
		return err
	}
	stage, err := os.MkdirTemp(parent, prefix+"*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(stage)
	tmp := filepath.Join(stage, "new")
	if err := copyTreeCtx(ctx, src, tmp); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return publishStaged(tmp, dst, filepath.Join(stage, "old"))
}

// publishStaged 把暂存的 tmp 换成 dst：rename 能直接覆盖时一步完成；dst 是非空目录时先把它挪到 old（暂存目录里，
// 随暂存目录删除），再换上新内容，失败则放回。
func publishStaged(tmp, dst, old string) error {
	err := os.Rename(tmp, dst)
	if err == nil {
		return nil
	}
	if _, lerr := os.Lstat(dst); lerr != nil {
		return err
	}
	if err := os.Rename(dst, old); err != nil {
		return err
	}
	if err := os.Rename(tmp, dst); err != nil {
		_ = os.Rename(old, dst)
		return err
	}
	return nil
}

// removeStaging 删除 parent 下以 prefix 开头的遗留暂存目录（分批读目录名）。
func removeStaging(ctx context.Context, parent, prefix string) error {
	f, err := os.Open(parent)
	if err != nil {
		return err
	}
	defer f.Close()
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		names, rerr := f.Readdirnames(walkBatch)
		for _, n := range names {
			if strings.HasPrefix(n, prefix) {
				if err := os.RemoveAll(filepath.Join(parent, n)); err != nil {
					return err
				}
			}
		}
		if errors.Is(rerr, io.EOF) {
			return nil
		}
		if rerr != nil {
			return rerr
		}
	}
}

// copyTreeCtx 把 src（文件或目录）复制为 dst（不跟随符号链接，保留权限位，跳过设备、管道与套接字）。
// 逐项、逐块检查 ctx。
func copyTreeCtx(ctx context.Context, src, dst string) error {
	return walkBatched(ctx, src, func(p string, d fs.DirEntry) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		rel, err := filepath.Rel(src, p)
		if err != nil {
			return err
		}
		target := filepath.Join(dst, rel)
		info, err := d.Info()
		if err != nil {
			return err
		}
		switch {
		case d.IsDir():
			return os.MkdirAll(target, info.Mode().Perm()|0o700)
		case info.Mode()&os.ModeSymlink != 0:
			link, err := os.Readlink(p)
			if err != nil {
				return err
			}
			if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
				return err
			}
			return os.Symlink(link, target)
		case info.Mode().IsRegular():
			return copyFileCtx(ctx, p, target, info.Mode().Perm())
		default:
			return nil // 设备、管道、套接字跳过
		}
	}, nil)
}

func copyFileCtx(ctx context.Context, src, dst string, mode os.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, mode)
	if err != nil {
		return err
	}
	for err == nil {
		if err = ctx.Err(); err != nil {
			break
		}
		_, err = io.CopyN(out, in, copyChunk)
	}
	if errors.Is(err, io.EOF) {
		err = nil
	}
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Chmod(dst, mode)
	}
	return err
}

// walkBatched 前序遍历 root（root 自身先访问，不跟随符号链接）：每个目录按 walkBatch 分批读取，每批之前检查 ctx，
// 超宽目录不会一次读进内存；同一目录内的顺序是目录本身的顺序（不排序）。fn 对目录返回 filepath.SkipDir 时不进入它。
// 打开或读取子目录失败时调用 onDirErr：返回 nil 则跳过该目录继续，onDirErr 为 nil 时直接返回该错误。
// 深度超过 walkMaxDepth 时报错。
func walkBatched(ctx context.Context, root string, fn func(path string, d fs.DirEntry) error, onDirErr func(path string, err error) error) error {
	fi, err := os.Lstat(root)
	if err != nil {
		return err
	}
	d := fs.FileInfoToDirEntry(fi)
	if err := fn(root, d); err != nil {
		if errors.Is(err, filepath.SkipDir) && d.IsDir() {
			return nil
		}
		return err
	}
	if !d.IsDir() {
		return nil
	}
	return walkDirBatched(ctx, root, 1, fn, onDirErr)
}

func walkDirBatched(ctx context.Context, dir string, depth int, fn func(string, fs.DirEntry) error, onDirErr func(string, error) error) error {
	dirErr := func(err error) error {
		if onDirErr == nil {
			return err
		}
		return onDirErr(dir, err)
	}
	if depth > walkMaxDepth {
		return dirErr(fmt.Errorf("%s: directory nesting exceeds %d levels", dir, walkMaxDepth))
	}
	f, err := os.Open(dir)
	if err != nil {
		return dirErr(err)
	}
	defer f.Close()
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		ents, rerr := f.ReadDir(walkBatch)
		for _, e := range ents {
			p := filepath.Join(dir, e.Name())
			if err := fn(p, e); err != nil {
				if errors.Is(err, filepath.SkipDir) && e.IsDir() {
					continue
				}
				return err
			}
			if e.IsDir() {
				if err := walkDirBatched(ctx, p, depth+1, fn, onDirErr); err != nil {
					return err
				}
			}
		}
		if errors.Is(rerr, io.EOF) {
			return nil
		}
		if rerr != nil {
			return dirErr(rerr)
		}
	}
}
