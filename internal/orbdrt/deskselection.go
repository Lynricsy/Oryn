package orbdrt

import (
	"bytes"
	"errors"
	"net"
	"slices"
	"strings"
	"time"

	"github.com/jezek/xgb"
	"github.com/jezek/xgb/xproto"
)

// 原样保留 X11 的实际类型、位宽和各块字节。INCR 的长度只是下界，甚至可能为零，
// 不按它预分配，也不把已经收到的大图再拼成一份连续内存。
type clipValue struct {
	typ    xproto.Atom
	format byte
	parts  [][]byte
}

func (v clipValue) size() int {
	n := 0
	for _, p := range v.parts {
		n += len(p)
	}
	return n
}

type clipData map[xproto.Atom]clipValue

// 连接属于这次复制，寿命止于下一次复制或 X 服务器退出，与观看者无关。
type selection struct {
	c                        *xgb.Conn
	conn                     net.Conn
	timestamp                xproto.Atom
	acquired                 xproto.Timestamp
	sock                     string
	win                      xproto.Window
	clipboard, targets, incr xproto.Atom
	mask                     uint32
	data                     clipData // 取得所有权后只读
}

const clipTimeout = 500 * time.Millisecond

// X 的握手、同步请求和等应用交出所有格式共用一个截止时间。直接限制底层
// socket，避免在服务器不应答时连 xgb 的优雅关闭也等不到。
func dialClipboard(sock string, deadline time.Time) (*xgb.Conn, net.Conn, error) {
	dialer := net.Dialer{Deadline: deadline}
	nc, err := dialer.Dial("unix", sock)
	if err != nil {
		return nil, nil, err
	}
	if err := nc.SetDeadline(deadline); err != nil {
		_ = nc.Close()
		return nil, nil, err
	}
	c, err := xgb.NewConnNet(nc)
	if err != nil {
		_ = nc.Close()
		return nil, nil, err
	}
	return c, nc, nil
}

func newSelection(sock string) (*selection, error) {
	c, nc, err := dialClipboard(sock, time.Now().Add(clipTimeout))
	if err != nil {
		return nil, err
	}
	s := xproto.Setup(c)
	win, err := xproto.NewWindowId(c)
	if err == nil {
		err = xproto.CreateWindowChecked(c, 0, win, s.DefaultScreen(c).Root, 0, 0, 1, 1, 0, xproto.WindowClassInputOnly, 0,
			xproto.CwEventMask, []uint32{xproto.EventMaskPropertyChange}).Check()
	}
	if err != nil {
		c.Close()
		return nil, err
	}
	x := &selection{c: c, conn: nc, sock: sock, win: win, mask: s.ResourceIdMask}
	x.timestamp = x.atom("TIMESTAMP")
	x.clipboard = x.atom("CLIPBOARD")
	x.targets = x.atom("TARGETS")
	x.incr = x.atom("INCR")
	if x.clipboard == 0 || x.targets == 0 || x.incr == 0 || x.timestamp == 0 {
		c.Close()
		return nil, errors.New("X clipboard unavailable")
	}
	return x, nil
}

func (x *selection) atom(name string) xproto.Atom {
	r, err := xproto.InternAtom(x.c, false, uint16(len(name)), name).Reply()
	if err != nil {
		return 0
	}
	return r.Atom
}

var errClipLimit = errors.New("desktop clipboard limit exceeded")
var errClipRead = errors.New("incomplete X selection")

// ICCCM 2.7：SelectionNotify 后删掉 INCR 属性启动传输；每读完一块就删除
// 属性许可对端发送下一块，直到零长度块。直接传输也按剩余预算限制 GetProperty。
func (x *selection) read(target xproto.Atom, limit int) (clipValue, error) {
	xproto.ConvertSelection(x.c, x.win, x.clipboard, target, x.clipboard, xproto.TimeCurrentTime)
	var v clipValue
	incr := false
	for {
		e, xerr := x.c.WaitForEvent()
		if e == nil || xerr != nil {
			return clipValue{}, errClipRead
		}
		if !incr {
			n, ok := e.(xproto.SelectionNotifyEvent)
			if !ok || n.Requestor != x.win || n.Target != target || n.Selection != x.clipboard {
				continue
			}
			if n.Property != x.clipboard {
				return clipValue{}, errClipRead
			}
		} else if !propertyEvent(e, x.win, x.clipboard, xproto.PropertyNewValue) {
			continue
		}
		p, err := xproto.GetProperty(x.c, true, x.win, x.clipboard, xproto.GetPropertyTypeAny, 0, uint32(limit+3)/4).Reply()
		if err != nil || p.Type == 0 || (p.Format != 8 && p.Format != 16 && p.Format != 32) {
			return clipValue{}, errClipRead
		}
		if p.BytesAfter != 0 || len(p.Value) > limit {
			return clipValue{}, errClipLimit
		}
		if !incr && p.Type == x.incr {
			// xclip 发的是空的 32 位 INCR 属性，没有长度下界。
			if p.Format != 32 || len(p.Value) > 4 {
				return clipValue{}, errClipRead
			}
			if len(p.Value) == 4 && xgb.Get32(p.Value) > uint32(limit) {
				return clipValue{}, errClipLimit
			}
			incr = true
			continue
		}
		if v.typ == 0 {
			v.typ, v.format = p.Type, p.Format
		}
		if p.Type != v.typ || p.Format != v.format {
			return clipValue{}, errClipRead
		}
		if incr && len(p.Value) == 0 {
			return v, nil
		}
		v.parts = append(v.parts, p.Value)
		if !incr {
			return v, nil
		}
		limit -= len(p.Value)
	}
}

func propertyEvent(e xgb.Event, win xproto.Window, atom xproto.Atom, state byte) bool {
	p, ok := e.(xproto.PropertyNotifyEvent)
	return ok && p.Window == win && p.Atom == atom && p.State == state
}

// 先取纯文字，再取 PNG 等通用图像。程序列出的格式不保证都能转换；
// 一种拒绝不影响其它格式，预算耗尽仍可交回已完整收到的部分。
func (x *selection) snapshot(d *desktop, l *clipLoan) {
	owner, err := xproto.GetSelectionOwner(x.c, x.clipboard).Reply()
	if err != nil || owner.Owner == 0 || uint32(owner.Owner)&^x.mask == 0 {
		return
	}
	l.original = owner.Owner
	if h := d.held; h != nil && h.win == owner.Owner {
		l.data = h.data
		return
	}
	l.fallback = true
	read := func(target xproto.Atom, limit int) (clipValue, error) {
		v, err := x.read(target, limit)
		if errors.Is(err, errClipLimit) {
			d.log.Warn("desktop clipboard limit exceeded", "maxBytes", clipLimit, "maxTargets", 64)
		}
		return v, err
	}
	p, err := read(x.targets, 64*4)
	if err != nil || p.typ != xproto.AtomAtom || p.format != 32 {
		return
	}
	l.fallback = false
	var text, images, others []xproto.Atom
	targets := bytes.Join(p.parts, nil)
	seen := map[xproto.Atom]bool{}
	for i := 0; i < len(targets); i += 4 {
		a := xproto.Atom(xgb.Get32(targets[i:]))
		if seen[a] {
			continue
		}
		seen[a] = true
		r, err := xproto.GetAtomName(x.c, a).Reply()
		if err != nil {
			if _, badAtom := errors.AsType[xproto.AtomError](err); badAtom {
				continue
			}
			l.fallback = true
			return
		}
		switch strings.ToLower(r.Name) {
		case "x-kde-passwordmanagerhint", "application/x-kde-passwordmanagerhint", "application/x-keepassxc",
			"application/x-secret", "application/x-password", "application/x-qt-windows-mime;value=\"excludeclipboardcontentfrommonitorprocessing\"":
			return
		case "targets", "timestamp", "multiple", "save_targets", "delete", "insert_selection", "insert_property", "length", "list_length":
			continue
		case "utf8_string", "text/plain;charset=utf-8", "text/plain", "text", "string", "compound_text", "text/plain;charset=utf-16":
			text = append(text, a)
		case "image/png":
			images = append(images, a)
		default:
			others = append(others, a)
		}
	}
	l.fallback = len(text) > 0
	l.data = clipData{}
	left := clipLimit
	for i, a := range slices.Concat(text, images, others) {
		v, err := read(a, left)
		if errors.Is(err, errClipLimit) {
			break
		}
		if err != nil {
			continue
		}
		if i < len(text) {
			l.fallback = false
		}
		left -= v.size()
		l.data[a] = v
	}
	end, err := xproto.GetSelectionOwner(x.c, x.clipboard).Reply()
	if err == nil && end.Owner != owner.Owner {
		l.data = nil
		l.fallback = false
	}
}

// Xvnc 的 STRING 和 TEXT 都返回类型 STRING，Latin-1 以外的码点各换成一个问号。
func (x *selection) addText(data clipData, b []byte) {
	utf8 := x.atom("UTF8_STRING")
	text := clipValue{utf8, 8, [][]byte{b}}
	data[utf8] = text
	data[x.atom("text/plain;charset=utf-8")] = text
	latin := b
	if bytes.IndexFunc(b, func(r rune) bool { return r >= 128 }) >= 0 {
		latin = make([]byte, 0, len(b))
		for _, r := range string(b) {
			if r > 255 {
				r = '?'
			}
			latin = append(latin, byte(r))
		}
	}
	legacy := clipValue{xproto.AtomString, 8, [][]byte{latin}}
	data[xproto.AtomString] = legacy
	data[x.atom("TEXT")] = legacy
}

// Xvnc 的选择窗口由 X 服务器自身分配（客户端号 0）。普通应用的窗口
// 总有非零的客户端号；没有所有者也不回填，尊重应用主动清空。
func (x *selection) vncOwns() bool {
	r, err := xproto.GetSelectionOwner(x.c, x.clipboard).Reply()
	return err == nil && r.Owner != 0 && uint32(r.Owner)&^x.mask == 0
}

func (x *selection) claim(d *desktop, data clipData, restore bool) bool {
	// 用属性事件取得 X 服务器时钟；TIMESTAMP 必须和这次取得所有权的时间相同。
	xproto.ChangeProperty(x.c, xproto.PropModeReplace, x.win, x.timestamp, xproto.AtomInteger, 32, 0, nil)
	for {
		ev, _ := x.c.WaitForEvent()
		if ev == nil {
			return false
		}
		if p, ok := ev.(xproto.PropertyNotifyEvent); ok && p.Atom == x.timestamp {
			x.acquired = p.Time
			break
		}
	}
	if restore {
		// 检查到交接之间不许插入新复制。只做本机 X 请求，不在 grab 中等别的客户端。
		xproto.GrabServer(x.c)
		defer xproto.UngrabServer(x.c)
		if !x.vncOwns() {
			return false
		}
	}
	if len(data) == 0 {
		xproto.SetSelectionOwner(x.c, 0, x.clipboard, xproto.TimeCurrentTime)
		return false
	}
	xproto.SetSelectionOwner(x.c, x.win, x.clipboard, x.acquired)
	owner, err := xproto.GetSelectionOwner(x.c, x.clipboard).Reply()
	if err != nil || owner.Owner != x.win || x.conn.SetDeadline(time.Time{}) != nil {
		return false
	}
	x.data = data
	if d != nil {
		d.held = x
	}
	go func() {
		x.serve()
		if d != nil {
			d.clipMu.Lock()
			if d.held == x {
				d.held = nil
			}
			d.clipMu.Unlock()
		}
		x.c.Close()
	}()
	return true
}

func (x *selection) serve() {
	targets := make([]byte, 4*(len(x.data)+2))
	xgb.Put32(targets, uint32(x.targets))
	xgb.Put32(targets[4:], uint32(x.timestamp))
	var stamp [4]byte
	xgb.Put32(stamp[:], uint32(x.acquired))
	i := 8
	for a := range x.data {
		xgb.Put32(targets[i:], uint32(a))
		i += 4
	}
	for {
		e, err := x.c.WaitForEvent()
		if e == nil && err == nil {
			return
		}
		switch r := e.(type) {
		case xproto.SelectionClearEvent:
			return
		case xproto.SelectionRequestEvent:
			n := xproto.SelectionNotifyEvent{Time: r.Time, Requestor: r.Requestor, Selection: r.Selection, Target: r.Target}
			v, ok := x.data[r.Target]
			if r.Target == x.targets {
				v, ok = clipValue{xproto.AtomAtom, 32, [][]byte{targets}}, true
			}
			if r.Target == x.timestamp {
				v, ok = clipValue{xproto.AtomInteger, 32, [][]byte{stamp[:]}}, true
			}
			if ok && r.Selection == x.clipboard && r.Owner == x.win {
				n.Property = r.Property
				if n.Property == 0 {
					n.Property = r.Target
				}
				if len(v.parts) > 1 || v.size() > clipChunk {
					if x.startTransfer(n, v) {
						continue
					}
					n.Property = 0
				} else {
					var b []byte
					if len(v.parts) > 0 {
						b = v.parts[0]
					}
					v.write(x.c, n, b)
				}
			}
			xproto.SendEvent(x.c, false, r.Requestor, 0, string(n.Bytes()))
		}
	}
}

func (v clipValue) write(c *xgb.Conn, n xproto.SelectionNotifyEvent, b []byte) {
	xproto.ChangeProperty(c, xproto.PropModeReplace, n.Requestor, n.Property, v.typ, v.format, uint32(len(b)/(int(v.format)/8)), b)
}

// 每笔 INCR 使用独立的事件订阅。接收者不取下一块也不阻塞其它粘贴，
// 退出或超时关连接即撤销订阅。并发有界，传输只引用原来的分片。
var clipboardTransfers = make(chan struct{}, 8)

func (x *selection) startTransfer(n xproto.SelectionNotifyEvent, v clipValue) bool {
	select {
	case clipboardTransfers <- struct{}{}:
	default:
		return false
	}
	go func() {
		defer func() { <-clipboardTransfers }()
		c, _, err := dialClipboard(x.sock, time.Now().Add(5*time.Second))
		if err != nil {
			return
		}
		defer c.Close()
		xproto.ChangeWindowAttributes(c, n.Requestor, xproto.CwEventMask, []uint32{xproto.EventMaskPropertyChange | xproto.EventMaskStructureNotify})
		var size [4]byte
		xgb.Put32(size[:], uint32(v.size()))
		xproto.ChangeProperty(c, xproto.PropModeReplace, n.Requestor, n.Property, x.incr, 32, 1, size[:])
		xproto.SendEvent(c, false, n.Requestor, 0, string(n.Bytes()))
		parts := v.parts
		var b []byte
		for {
			e, xerr := c.WaitForEvent()
			if e == nil || xerr != nil {
				return
			}
			if _, ok := e.(xproto.DestroyNotifyEvent); ok {
				return
			}
			if !propertyEvent(e, n.Requestor, n.Property, xproto.PropertyDelete) {
				continue
			}
			if len(b) == 0 && len(parts) > 0 {
				b, parts = parts[0], parts[1:]
			}
			k := min(len(b), clipChunk)
			v.write(c, n, b[:k])
			if k == 0 {
				return
			}
			b = b[k:]
		}
	}()
	return true
}
