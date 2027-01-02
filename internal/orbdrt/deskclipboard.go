package orbdrt

import (
	"bytes"
	"compress/zlib"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"time"

	"github.com/jezek/xgb/xproto"
)

const (
	clipLimit = 16 << 20  // 所有格式合计
	clipChunk = 240 << 10 // 小于 X11 单条 ChangeProperty 的上限
)

// deskInput 把协商过的输入帧按顺序交给 X11 或 Xvnc。反向是原始 RFB。
// ReadFrom 由 pipeConns 的 io.Copy 调用；半关闭 Xvnc 前要先归还选择区。
type deskInput struct {
	net.Conn
	desk *desktop
	sock string
}

func (in *deskInput) ReadFrom(r io.Reader) (int64, error) {
	var header [4]byte
	var total int64
	var buf [32 << 10]byte
	for {
		if _, err := io.ReadFull(r, header[:]); err != nil {
			if err == io.EOF {
				return total, nil
			}
			return total, err
		}
		frame := binary.BigEndian.Uint32(header[:])
		n := frame &^ (1 << 31)
		if n > 1<<20 { // 与桌面 WS 的单条消息上限一致
			return total, errors.New("desktop input frame too large")
		}
		if frame != n {
			cmd := make([]byte, n)
			if _, err := io.ReadFull(r, cmd); err != nil {
				return total, err
			}
			if err := in.command(cmd); err != nil {
				return total, err
			}
		} else {
			for remain := int(n); remain > 0; {
				chunk := buf[:min(remain, len(buf))]
				if _, err := io.ReadFull(r, chunk); err != nil {
					return total, err
				}
				if _, err := in.Conn.Write(chunk); err != nil {
					return total, err
				}
				remain -= len(chunk)
			}
		}
		total += 4 + int64(n)
	}
}

func (in *deskInput) CloseWrite() error {
	in.finish()
	return in.Conn.(*net.UnixConn).CloseWrite()
}

// 每块屏只有一个借用者。第二个观看者接着输入时移交同一份原件，旧连接
// 的迟到归还和旧定时器不能干扰它。新复制由 X11 所有者判定，不比较文本。
type clipLoan struct {
	in       *deskInput
	original xproto.Window
	data     clipData
	fallback bool
	cached   []byte
	timer    *time.Timer
}

func (in *deskInput) finish() {
	d := in.desk
	d.clipMu.Lock()
	defer d.clipMu.Unlock()
	if d.loan != nil && d.loan.in == in {
		d.restoreLoan(true)
	}
}

func (d *desktop) forgetLoan() {
	if d.loan != nil {
		d.loan.timer.Stop()
		d.loan = nil
	}
}

func (d *desktop) restoreLoan(disconnecting bool) {
	l := d.loan
	d.forgetLoan()
	x, err := newSelection(l.in.sock)
	if err != nil {
		return
	}
	// RFB 和 X11 是两条 socket。写完通知紧接着断开时，Xvnc 可能还没处理；
	// 只在断线且仍是原持有者时等待。正常归还不能因原窗口再次复制而阻塞输入。
	for disconnecting && l.original != 0 {
		owner, err := xproto.GetSelectionOwner(x.c, x.clipboard).Reply()
		if err != nil || (owner.Owner != l.original && uint32(owner.Owner)&^x.mask != 0) {
			x.c.Close()
			return
		}
		if owner.Owner != l.original {
			break
		}
		time.Sleep(2 * time.Millisecond)
	}
	if l.fallback && len(l.cached) > 0 {
		if l.data == nil {
			l.data = clipData{}
		}
		x.addText(l.data, l.cached)
	}
	if !x.claim(d, l.data, true) {
		x.c.Close()
	}
}

func (in *deskInput) command(cmd []byte) error {
	d := in.desk
	d.clipMu.Lock()
	defer d.clipMu.Unlock()
	switch {
	case bytes.Equal(cmd, []byte("restore")):
		if l := d.loan; l != nil && l.in == in {
			d.restoreLoan(false)
		}
	case bytes.Equal(cmd, []byte("forget")):
		d.forgetLoan()
	case bytes.HasPrefix(cmd, []byte("put:")):
		d.forgetLoan()
		x, err := newSelection(in.sock)
		if err == nil {
			data := clipData{}
			x.addText(data, cmd[4:])
			if x.claim(d, data, false) {
				return nil
			}
			x.c.Close()
		}
		d.log.Warn("desktop clipboard unavailable; using VNC")
		return in.vncPaste(cmd[4:])
	case bytes.Equal(cmd, []byte("save")), bytes.HasPrefix(cmd, []byte("save:")):
		x, err := newSelection(in.sock)
		if err != nil {
			return nil
		}
		defer x.c.Close()
		l := d.loan
		if l != nil && !x.vncOwns() {
			d.forgetLoan()
			l = nil
		}
		if l == nil {
			l = &clipLoan{}
			x.snapshot(d, l)
			if l.fallback && len(cmd) > 5 {
				l.cached = cmd[5:]
			}
			d.loan = l
		} else {
			l.timer.Stop()
		}
		l.in = in
		// 网页切到后台可能停掉计时器。正常由网页在粘贴完成后归还，
		// 兜底覆盖等待取字（1.5 秒）、插入和停手（1.2 秒）。
		var timer *time.Timer
		timer = time.AfterFunc(3*time.Second, func() {
			d.clipMu.Lock()
			defer d.clipMu.Unlock()
			if d.loan == l && l.timer == timer {
				d.restoreLoan(false)
			}
		})
		l.timer = timer
	}
	return nil
}

// X11 不可用时，按 noVNC 原来的顺序发扩展剪贴板 Notify 和 Provide，
// 仍走同一连接，不能让后面的 Ctrl+V 抢先。失败交给管道关闭处理。
func (in *deskInput) vncPaste(text []byte) error {
	var msg bytes.Buffer
	msg.Write([]byte{6, 0, 0, 0, 255, 255, 255, 252, 8, 0, 0, 1})
	msg.Write([]byte{6, 0, 0, 0, 0, 0, 0, 0, 16, 0, 0, 1})
	text = bytes.ReplaceAll(text, []byte("\r\n"), []byte("\n"))
	text = bytes.ReplaceAll(text, []byte("\r"), []byte("\n"))
	text = bytes.ReplaceAll(text, []byte("\n"), []byte("\r\n"))
	w := zlib.NewWriter(&msg)
	var size [4]byte
	binary.BigEndian.PutUint32(size[:], uint32(len(text)+1))
	_, _ = w.Write(size[:])
	_, _ = w.Write(text)
	_, _ = w.Write([]byte{0})
	if err := w.Close(); err != nil {
		return err
	}
	binary.BigEndian.PutUint32(msg.Bytes()[16:], uint32(20-msg.Len()))
	if err := in.SetWriteDeadline(time.Now().Add(clipTimeout)); err != nil {
		return err
	}
	defer in.SetWriteDeadline(time.Time{})
	_, err := msg.WriteTo(in.Conn)
	return err
}
