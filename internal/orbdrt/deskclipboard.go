package orbdrt

import (
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"time"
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
			in.command(cmd)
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
	in    *deskInput
	x     *selection
	data  clipData
	timer *time.Timer
}

func (in *deskInput) finish() {
	d := in.desk
	d.clipMu.Lock()
	defer d.clipMu.Unlock()
	if d.loan != nil && d.loan.in == in {
		d.endLoan(true)
	}
}

func (d *desktop) endLoan(restore bool) {
	l := d.loan
	if l == nil {
		return
	}
	d.loan = nil
	l.timer.Stop()
	if !restore || !l.x.claim(d, l.data, true) {
		l.x.c.Close()
	}
}

func (in *deskInput) command(cmd []byte) {
	d := in.desk
	d.clipMu.Lock()
	defer d.clipMu.Unlock()
	switch {
	case bytes.Equal(cmd, []byte("restore")):
		if d.loan != nil && d.loan.in == in {
			d.endLoan(true)
		}
	case bytes.Equal(cmd, []byte("forget")):
		d.endLoan(false)
	case bytes.HasPrefix(cmd, []byte("put:")):
		d.endLoan(false)
		x, err := newSelection(in.sock)
		if err != nil {
			return
		}
		utf8 := x.atom("UTF8_STRING")
		text := clipValue{utf8, 8, [][]byte{cmd[4:]}}
		data := clipData{utf8: text, x.atom("TEXT"): text, x.atom("text/plain;charset=utf-8"): text}
		if !x.claim(d, data, false) {
			x.c.Close()
		}
	case bytes.Equal(cmd, []byte("save")):
		l := d.loan
		if l != nil && !l.x.vncOwns() {
			d.endLoan(false)
			l = nil
		}
		if l == nil {
			x, err := newSelection(in.sock)
			if err != nil {
				return
			}
			l = &clipLoan{x: x, data: x.snapshot(d)}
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
				d.endLoan(true)
			}
		})
		l.timer = timer
	}
}
