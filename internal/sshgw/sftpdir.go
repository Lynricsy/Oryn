package sshgw

import (
	"bufio"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"sync"
	"time"

	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"
)

// 目录按批读取。pkg/sftp 的 ReadDir 只能整目录读完再返回，没有条目上限；列一个几十万项的目录就要把全部条目
// 堆在内存里（还要逐个补元数据、排序）才截断。这里在同一条上游 SSH 连接上另开一条 sftp 子系统通道，自己发
// OPENDIR / READDIR：每批是服务端一次 READDIR 应答，调用方处理完一批再决定要不要下一批，够数即停；ctx 取消或
// 到期时关闭通道，阻塞中的读立即返回。只实现目录枚举这一小段协议（SFTP v3），其余操作仍走 pkg/sftp。

const (
	sftpInit     = 1
	sftpVersion  = 2
	sftpClose    = 4
	sftpOpendir  = 11
	sftpReaddir  = 12
	sftpStatus   = 101
	sftpHandle   = 102
	sftpName     = 104
	sftpStatusOK = 0
	sftpEOF      = 1
	sftpNoSuch   = 2
	sftpPermDeny = 3

	attrSize     = 0x1
	attrUIDGID   = 0x2
	attrPerms    = 0x4
	attrACMod    = 0x8
	attrExtended = 0x80000000

	// dirPacketMax 是一个应答包的上限：OpenSSH 的 READDIR 应答远小于它，超过的按协议错误处理，不按对端给的长度分配内存。
	dirPacketMax = 1 << 20
)

var errSftpProto = errors.New("sftp: 目录应答格式不对")

// dirSession 是一条只用来枚举目录的 sftp 子系统通道（单个调用方顺序使用）。
type dirSession struct {
	ch   ssh.Channel
	br   *bufio.Reader
	id   uint32
	stop func() bool
	buf  []byte
}

// openDirSession 在 c 上开一条 sftp 子系统通道并完成版本协商；ctx 结束时通道被关闭。
func openDirSession(ctx context.Context, c *ssh.Client) (*dirSession, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	ch, reqs, err := c.OpenChannel("session", nil)
	if err != nil {
		return nil, ctxErr(ctx, err)
	}
	go ssh.DiscardRequests(reqs)
	d := &dirSession{ch: ch, br: bufio.NewReader(ch)}
	d.stop = context.AfterFunc(ctx, func() { _ = ch.Close() })
	ok, err := ch.SendRequest("subsystem", true, ssh.Marshal(struct{ Name string }{"sftp"}))
	if err == nil && !ok {
		err = errors.New("sftp: 目标机拒绝了 sftp 子系统")
	}
	if err == nil {
		err = d.send(sftpInit, binary.BigEndian.AppendUint32(nil, 3))
	}
	if err == nil {
		var typ byte
		typ, _, err = d.recv()
		if err == nil && typ != sftpVersion {
			err = errSftpProto
		}
	}
	if err != nil {
		d.Close()
		return nil, ctxErr(ctx, err)
	}
	return d, nil
}

// Close 关闭通道（幂等）。
func (d *dirSession) Close() {
	d.stop()
	_ = d.ch.Close()
}

// list 按批枚举 dir（不含 . 与 ..）：每批调一次 fn，fn 返回 false 即停。返回已读的批数。
func (d *dirSession) list(ctx context.Context, dir string, fn func([]os.FileInfo) bool) (int, error) {
	h, err := d.opendir(dir)
	if err != nil {
		return 0, ctxErr(ctx, err)
	}
	batches := 0
	for {
		if err := ctx.Err(); err != nil {
			return batches, err
		}
		fis, err := d.readdir(h)
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return batches, ctxErr(ctx, err)
		}
		batches++
		if !fn(fis) {
			break
		}
	}
	return batches, ctxErr(ctx, d.closeHandle(h))
}

func (d *dirSession) opendir(dir string) (string, error) {
	id, err := d.request(sftpOpendir, appendString(nil, dir))
	if err != nil {
		return "", err
	}
	typ, data, err := d.reply(id)
	if err != nil {
		return "", err
	}
	switch typ {
	case sftpHandle:
		h, _, ok := readString(data)
		if !ok {
			return "", errSftpProto
		}
		return h, nil
	case sftpStatus:
		return "", statusErr(data, dir)
	}
	return "", errSftpProto
}

func (d *dirSession) readdir(h string) ([]os.FileInfo, error) {
	id, err := d.request(sftpReaddir, appendString(nil, h))
	if err != nil {
		return nil, err
	}
	typ, data, err := d.reply(id)
	if err != nil {
		return nil, err
	}
	switch typ {
	case sftpName:
		return parseNames(data)
	case sftpStatus:
		return nil, statusErr(data, "")
	}
	return nil, errSftpProto
}

func (d *dirSession) closeHandle(h string) error {
	id, err := d.request(sftpClose, appendString(nil, h))
	if err != nil {
		return err
	}
	typ, data, err := d.reply(id)
	if err != nil {
		return err
	}
	if typ != sftpStatus {
		return errSftpProto
	}
	return statusErr(data, "")
}

// request 发一个带请求 id 的包，返回 id。
func (d *dirSession) request(typ byte, payload []byte) (uint32, error) {
	d.id++
	return d.id, d.send(typ, append(binary.BigEndian.AppendUint32(nil, d.id), payload...))
}

// reply 读一个应答并核对请求 id，返回类型与 id 之后的内容。
func (d *dirSession) reply(id uint32) (byte, []byte, error) {
	typ, data, err := d.recv()
	if err != nil {
		return 0, nil, err
	}
	if len(data) < 4 || binary.BigEndian.Uint32(data) != id {
		return 0, nil, errSftpProto
	}
	return typ, data[4:], nil
}

func (d *dirSession) send(typ byte, body []byte) error {
	pkt := binary.BigEndian.AppendUint32(make([]byte, 0, 5+len(body)), uint32(1+len(body)))
	pkt = append(append(pkt, typ), body...)
	_, err := d.ch.Write(pkt)
	return err
}

// recv 读一个包；复用缓冲区，返回的切片在下一次 recv 之前有效。
func (d *dirSession) recv() (byte, []byte, error) {
	var hdr [5]byte
	if _, err := io.ReadFull(d.br, hdr[:]); err != nil {
		return 0, nil, err
	}
	n := binary.BigEndian.Uint32(hdr[:4])
	if n < 1 || n > dirPacketMax {
		return 0, nil, errSftpProto
	}
	if cap(d.buf) < int(n-1) {
		d.buf = make([]byte, n-1)
	}
	b := d.buf[:n-1]
	if _, err := io.ReadFull(d.br, b); err != nil {
		return 0, nil, err
	}
	return hdr[4], b, nil
}

// ctxErr 在 ctx 已结束时把通道被关导致的读写错误换成 ctx 的错误。
func ctxErr(ctx context.Context, err error) error {
	if err != nil && ctx.Err() != nil {
		return ctx.Err()
	}
	return err
}

// statusErr 把 STATUS 应答换成错误：OK → nil，EOF → io.EOF，不存在 / 无权限 → 对应的 fs 错误。
func statusErr(data []byte, p string) error {
	if len(data) < 4 {
		return errSftpProto
	}
	code := binary.BigEndian.Uint32(data)
	msg, _, _ := readString(data[4:])
	switch code {
	case sftpStatusOK:
		return nil
	case sftpEOF:
		return io.EOF
	case sftpNoSuch:
		return &fs.PathError{Op: "opendir", Path: p, Err: fs.ErrNotExist}
	case sftpPermDeny:
		return &fs.PathError{Op: "opendir", Path: p, Err: fs.ErrPermission}
	}
	return fmt.Errorf("sftp: %s（状态码 %d）", msg, code)
}

// parseNames 解析 NAME 应答：count，然后每项 filename、longname、ATTRS。
func parseNames(data []byte) ([]os.FileInfo, error) {
	if len(data) < 4 {
		return nil, errSftpProto
	}
	n := binary.BigEndian.Uint32(data)
	data = data[4:]
	// 每项至少 4+4+4 字节：按剩余长度约束 count，不按对端声明的数量预分配
	if uint64(n)*12 > uint64(len(data)) {
		return nil, errSftpProto
	}
	out := make([]os.FileInfo, 0, n)
	for range n {
		name, rest, ok := readString(data)
		if !ok {
			return nil, errSftpProto
		}
		if _, rest, ok = readString(rest); !ok {
			return nil, errSftpProto
		}
		var st sftp.FileStat
		if rest, ok = parseAttrs(rest, &st); !ok {
			return nil, errSftpProto
		}
		data = rest
		if name == "." || name == ".." {
			continue
		}
		out = append(out, &dirInfo{name: name, st: st})
	}
	return out, nil
}

func parseAttrs(b []byte, st *sftp.FileStat) ([]byte, bool) {
	u32 := func() (uint32, bool) {
		if len(b) < 4 {
			return 0, false
		}
		v := binary.BigEndian.Uint32(b)
		b = b[4:]
		return v, true
	}
	flags, ok := u32()
	if !ok {
		return nil, false
	}
	if flags&attrSize != 0 {
		if len(b) < 8 {
			return nil, false
		}
		st.Size, b = binary.BigEndian.Uint64(b), b[8:]
	}
	if flags&attrUIDGID != 0 {
		if st.UID, ok = u32(); !ok {
			return nil, false
		}
		if st.GID, ok = u32(); !ok {
			return nil, false
		}
	}
	if flags&attrPerms != 0 {
		if st.Mode, ok = u32(); !ok {
			return nil, false
		}
	}
	if flags&attrACMod != 0 {
		if st.Atime, ok = u32(); !ok {
			return nil, false
		}
		if st.Mtime, ok = u32(); !ok {
			return nil, false
		}
	}
	if flags&attrExtended != 0 {
		n, ok := u32()
		if !ok {
			return nil, false
		}
		for range n {
			var rest []byte
			if _, rest, ok = readString(b); !ok {
				return nil, false
			}
			if _, rest, ok = readString(rest); !ok {
				return nil, false
			}
			b = rest
		}
	}
	return b, true
}

func appendString(b []byte, s string) []byte {
	return append(binary.BigEndian.AppendUint32(b, uint32(len(s))), s...)
}

func readString(b []byte) (string, []byte, bool) {
	if len(b) < 4 {
		return "", nil, false
	}
	n := binary.BigEndian.Uint32(b)
	if uint64(n) > uint64(len(b)-4) {
		return "", nil, false
	}
	return string(b[4 : 4+n]), b[4+n:], true
}

// dirInfo 是 READDIR 返回的一项（lstat 语义：符号链接是链接本身）。
type dirInfo struct {
	name string
	st   sftp.FileStat
}

func (fi *dirInfo) Name() string       { return fi.name }
func (fi *dirInfo) Size() int64        { return int64(fi.st.Size) }
func (fi *dirInfo) Mode() os.FileMode  { return fi.st.FileMode() }
func (fi *dirInfo) ModTime() time.Time { return fi.st.ModTime() }
func (fi *dirInfo) IsDir() bool        { return fi.Mode().IsDir() }
func (fi *dirInfo) Sys() any           { return &fi.st }

// sftpWatch 记录一条 SFTP 连接上「已发出、尚未应答」的请求，用来认出卡死的连接：SFTP 每个请求恰有一个应答，
// 按包计数（每个包以 4 字节长度开头）。有未答请求且距上次收到应答（或开始等待）超过期限，就是上游卡住了——
// pkg/sftp 的调用没有期限，卡住时持有连接的请求永远不还 busy，闲置回收也就永远轮不到它。
type sftpWatch struct {
	mu      sync.Mutex
	pending int
	since   time.Time
	now     func() time.Time
}

func newSftpWatch() *sftpWatch { return &sftpWatch{now: time.Now} }

func (w *sftpWatch) sent(n int) {
	if n == 0 {
		return
	}
	w.mu.Lock()
	if w.pending == 0 {
		w.since = w.now()
	}
	w.pending += n
	w.mu.Unlock()
}

func (w *sftpWatch) received(n int) {
	if n == 0 {
		return
	}
	w.mu.Lock()
	w.pending = max(0, w.pending-n)
	w.since = w.now()
	w.mu.Unlock()
}

// stuck 报告是否有请求已等待超过 ttl 而期间一个应答也没收到。
func (w *sftpWatch) stuck(now time.Time, ttl time.Duration) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.pending > 0 && now.Sub(w.since) > ttl
}

// frameCounter 从字节流里数出完整的 SFTP 包（4 字节大端长度 + 正文）。单个方向单 goroutine 使用。
type frameCounter struct {
	hdr    [4]byte
	hn     int
	remain uint32
}

func (f *frameCounter) feed(b []byte) (frames int) {
	for len(b) > 0 {
		if f.remain > 0 {
			k := min(uint32(len(b)), f.remain)
			f.remain -= k
			b = b[k:]
			if f.remain == 0 {
				frames++
			}
			continue
		}
		k := copy(f.hdr[f.hn:], b)
		f.hn += k
		b = b[k:]
		if f.hn == 4 {
			f.hn = 0
			f.remain = binary.BigEndian.Uint32(f.hdr[:])
			if f.remain == 0 {
				frames++
			}
		}
	}
	return frames
}

// watchedReader / watchedWriter 包住 sftp 子系统通道，按包更新 sftpWatch。
type watchedReader struct {
	r  io.Reader
	w  *sftpWatch
	fc frameCounter
}

func (r *watchedReader) Read(p []byte) (int, error) {
	n, err := r.r.Read(p)
	r.w.received(r.fc.feed(p[:n]))
	return n, err
}

type watchedWriter struct {
	wc io.WriteCloser
	w  *sftpWatch
	fc frameCounter
}

func (w *watchedWriter) Write(p []byte) (int, error) {
	n, err := w.wc.Write(p)
	w.w.sent(w.fc.feed(p[:n]))
	return n, err
}

func (w *watchedWriter) Close() error { return w.wc.Close() }

// newWatchedSftp 在 c 上开 sftp 子系统并建 pkg/sftp 客户端，读写经 sftpWatch 计数。
func newWatchedSftp(c *ssh.Client) (*sftp.Client, *sftpWatch, error) {
	ch, reqs, err := c.OpenChannel("session", nil)
	if err != nil {
		return nil, nil, err
	}
	go ssh.DiscardRequests(reqs)
	ok, err := ch.SendRequest("subsystem", true, ssh.Marshal(struct{ Name string }{"sftp"}))
	if err == nil && !ok {
		err = errors.New("目标机拒绝了 sftp 子系统")
	}
	if err != nil {
		_ = ch.Close()
		return nil, nil, err
	}
	w := newSftpWatch()
	cl, err := sftp.NewClientPipe(&watchedReader{r: ch, w: w}, &watchedWriter{wc: ch, w: w})
	if err != nil {
		_ = ch.Close()
		return nil, nil, err
	}
	return cl, w, nil
}
