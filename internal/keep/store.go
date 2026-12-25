// Package keep 在控制面留存只存在于 orb 磁盘上、主人还要用的内容：会话附属文件（local://、大输出全文、旁问记录、改动日志）。
// orb 随时可能整个没了，会话里却只写着这些文件的引用。
//
// 每轮结束后只取变了的部分；没有变化就什么也不写（orb 与控制面的数据库常在同一块盘上）。内容可能含密钥，一律加密落盘。
package keep

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"sync"
	"syscall"
	"time"

	"github.com/Lynricsy/Oryn/internal/ids"
	"github.com/Lynricsy/Oryn/internal/secrets"
	"github.com/Lynricsy/Oryn/internal/store"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

// DirName 是 data_dir 下存放较大密文的目录。
const DirName = "kept"

const (
	blobPrefix = "kep"
	// inlineMax 以内的内容放进数据库：这个大小以下，SQLite 存取比单独建文件快，也省掉每个文件一次建立与 fsync
	// （https://sqlite.org/intern-v-extern-blob.html）。
	inlineMax = 100 << 10
	// orphanAge 之前的文件没有对应的行才算遗留：写文件先于提交事务。
	orphanAge = time.Hour
)

// ErrNotFound 表示没有这份留存。
var ErrNotFound = errors.New("keep: not found")

// ErrMissing 表示登记还在，内容文件不在了：数据库与 data_dir/kept 不是同一时刻的（只恢复了数据库，或目录丢了）。
var ErrMissing = errors.New("keep: kept content is missing on this server")

// errDamaged 表示内容读得到，却不是存下的那一份。
var errDamaged = errors.New("keep: kept content does not match its checksum")

// lost 报告 err 说明内容已经读不出来（不在、损坏、磁盘坏道）：重试没有用。读库失败、句柄用完等不算，照常报错。
func lost(err error) bool {
	return errors.Is(err, errDamaged) || errors.Is(err, secrets.ErrUnreadable) || errors.Is(err, secrets.ErrStreamCorrupt) ||
		errors.Is(err, os.ErrNotExist) || errors.Is(err, syscall.EIO)
}

// Sealer 以主密钥加解密（*secrets.Box 实现）。
type Sealer interface {
	Seal(name string, plain []byte) ([]byte, error)
	Open(name string, sealed []byte) ([]byte, error)
	SealStream(dst io.Writer, name string) (io.WriteCloser, error)
	OpenStream(src io.Reader, name string) (io.Reader, error)
}

// blobs 存放加密的内容块。
type blobs struct {
	st  *store.Store
	box Sealer
	dir string
	// room 确认再写 more 字节后数据盘仍有留空、留存没超过总量；written 是写好、还没登记的字节数。
	room func(ctx context.Context, more, written int64) error
	// held 是写好、还没有登记也没有放弃的块（id → struct{}）：一批里还有大文件在传时，先写好的可能已经放了很久。
	held sync.Map
}

// roomEvery 是写大文件途中每隔多少字节再看一次放不放得下：长度事先不一定知道。
const roomEvery = 64 << 20

type roomReader struct {
	r             io.Reader
	room          func(written int64) error
	written, next int64
}

func (r *roomReader) Read(b []byte) (int, error) {
	if r.written >= r.next {
		if err := r.room(r.written); err != nil {
			return 0, err
		}
		r.next = r.written + roomEvery
	}
	n, err := r.r.Read(b)
	r.written += int64(n)
	return n, err
}

// blob 是写好、还没登记进库的一块：insert 与引用它的行同一事务。
type blob struct {
	id     string
	size   int64
	sealed []byte // nil = 在文件里
}

func aad(id string) string { return "kept/" + id }

func (b *blobs) path(id string) string { return filepath.Join(b.dir, id) }

// put 读完 r 并加密写好。随后要么登记并 settle，要么 drop；进程中途没了的由 sweep 清掉。
func (b *blobs) put(ctx context.Context, r io.Reader) (blob, error) {
	out := blob{id: ids.New(blobPrefix)}
	r = &roomReader{r: r, room: func(written int64) error { return b.room(ctx, 0, written) }}
	head := make([]byte, inlineMax+1)
	n, err := io.ReadFull(r, head)
	head = head[:n]
	switch {
	case errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF):
		out.size = int64(n)
		out.sealed, err = b.box.Seal(aad(out.id), head)
		return out, err
	case err != nil:
		return blob{}, err
	}
	b.held.Store(out.id, struct{}{})
	if out.size, err = b.writeFile(out.id, io.MultiReader(bytes.NewReader(head), r)); err != nil {
		b.held.Delete(out.id)
	}
	return out, err
}

// settle 在登记提交之后调用：此后由库里的行保住它。
func (b *blobs) settle(bl blob) { b.held.Delete(bl.id) }

func (b *blobs) writeFile(id string, r io.Reader) (n int64, err error) {
	if err := os.MkdirAll(b.dir, 0o700); err != nil {
		return 0, err
	}
	tmp := b.path(id) + ".tmp"
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return 0, err
	}
	defer func() {
		if err != nil {
			_ = f.Close()
			_ = os.Remove(tmp)
		}
	}()
	w, err := b.box.SealStream(f, aad(id))
	if err != nil {
		return 0, err
	}
	if n, err = io.Copy(w, r); err != nil {
		return 0, err
	}
	if err := errors.Join(w.Close(), f.Sync(), f.Close()); err != nil {
		return 0, err
	}
	if err := os.Rename(tmp, b.path(id)); err != nil {
		return 0, err
	}
	return n, syncDir(b.dir)
}

func syncDir(dir string) error {
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	return errors.Join(d.Sync(), d.Close())
}

func (bl blob) insert(ctx context.Context, q *db.Queries) error {
	return q.InsertKeptBlob(ctx, db.InsertKeptBlobParams{ID: bl.id, Size: bl.size, Sealed: bl.sealed})
}

// drop 删掉没能登记的一块。
func (b *blobs) drop(bl blob) {
	if bl.id != "" && bl.sealed == nil {
		_ = os.Remove(b.path(bl.id))
		b.held.Delete(bl.id)
	}
}

// gone 报告文件里的一块是不是不在了；别的读取错误照样返回，不当成不在。
func (b *blobs) gone(id string) (bool, error) {
	_, err := os.Stat(b.path(id))
	if errors.Is(err, os.ErrNotExist) {
		return true, nil
	}
	return false, err
}

// open 返回解密后的内容；读到 io.EOF 才算完整。
func (b *blobs) open(ctx context.Context, id string) (io.ReadCloser, error) {
	row, err := b.st.Reader().GetKeptBlob(ctx, id)
	if err != nil {
		return nil, err
	}
	if row.Sealed != nil {
		plain, err := b.box.Open(aad(id), row.Sealed)
		if err != nil {
			return nil, err
		}
		return io.NopCloser(bytes.NewReader(plain)), nil
	}
	f, err := os.Open(b.path(id))
	if err != nil {
		return nil, err
	}
	r, err := b.box.OpenStream(f, aad(id))
	if err != nil {
		_ = f.Close()
		return nil, err
	}
	return struct {
		io.Reader
		io.Closer
	}{r, f}, nil
}

// sweep 删掉没有登记的文件：写到一半、提交前中断的，以及行已经随线程删掉的。
func (b *blobs) sweep(ctx context.Context, now time.Time) error {
	ents, err := os.ReadDir(b.dir)
	if errors.Is(err, os.ErrNotExist) || len(ents) == 0 {
		return nil
	}
	if err != nil {
		return err
	}
	live := map[string]bool{}
	b.held.Range(func(id, _ any) bool { // 先记下在途的再查库：其间登记了的两边至少有一边看得到
		live[id.(string)], live[id.(string)+".tmp"] = true, true
		return true
	})
	rows, err := b.st.Reader().ListKeptBlobFiles(ctx)
	if err != nil {
		return err
	}
	for _, id := range rows {
		live[id] = true
	}
	for _, e := range ents {
		if live[e.Name()] {
			continue
		}
		if st, err := e.Info(); err != nil || now.Sub(st.ModTime()) < orphanAge {
			continue
		}
		if err := os.Remove(b.path(e.Name())); err != nil {
			slog.Warn("keep: 删除没有登记的留存文件失败", "file", e.Name(), "err", err)
		}
	}
	return nil
}

// partsReader 依次读出几块。密文只能从头解，Seek 之后跳过整块，再在块里读到位置。
type partsReader struct {
	ctx   context.Context
	b     *blobs
	parts []db.ListKeptFilePartsRow
	next  int   // cur 之后的那一块
	pos   int64 // 下一次读的位置
	cur   io.ReadCloser
}

func (p *partsReader) Read(buf []byte) (int, error) {
	for {
		if p.cur == nil {
			if p.next >= len(p.parts) {
				return 0, io.EOF
			}
			c, err := p.b.open(p.ctx, p.parts[p.next].ID)
			if err != nil {
				return 0, fmt.Errorf("open kept part: %w", err)
			}
			p.cur = c
			p.next++
		}
		n, err := p.cur.Read(buf)
		p.pos += int64(n)
		if errors.Is(err, io.EOF) {
			_ = p.cur.Close()
			p.cur, err = nil, nil
		}
		if n > 0 || err != nil {
			return n, err
		}
	}
}

func (p *partsReader) Seek(off int64, whence int) (int64, error) {
	var size int64
	for _, q := range p.parts {
		size += q.Size
	}
	switch whence {
	case io.SeekCurrent:
		off += p.pos
	case io.SeekEnd:
		off += size
	}
	if off < 0 {
		return 0, errors.New("keep: seek before start")
	}
	if off == p.pos {
		return off, nil
	}
	if p.cur != nil {
		_ = p.cur.Close()
		p.cur = nil
	}
	p.next, p.pos = 0, 0
	for p.next < len(p.parts) && off-p.pos >= p.parts[p.next].Size {
		p.pos += p.parts[p.next].Size
		p.next++
	}
	if skip := off - p.pos; skip > 0 && p.next < len(p.parts) {
		if _, err := io.CopyN(io.Discard, p, skip); err != nil {
			return 0, err
		}
	}
	p.pos = off
	return off, nil
}

func (p *partsReader) Close() error {
	if p.cur == nil {
		return nil
	}
	return p.cur.Close()
}
