package orbdrt

import (
	"bytes"
	"errors"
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
	sock                     string
	win                      xproto.Window
	clipboard, targets, incr xproto.Atom
	mask                     uint32
	data                     clipData // 取得所有权后只读
}

func newSelection(sock string) (*selection, error) {
	c, err := (&xwm{sock: sock}).dial()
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
	x := &selection{c: c, sock: sock, win: win, mask: s.ResourceIdMask}
	x.clipboard = x.atom("CLIPBOARD")
	x.targets = x.atom("TARGETS")
	x.incr = x.atom("INCR")
	if x.clipboard == 0 || x.targets == 0 || x.incr == 0 {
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

func (x *selection) snapshot(d *desktop) clipData {
	// 同一个上限管住所有格式，遇到不应答的应用不能卡住键盘输入。
	timer := time.AfterFunc(500*time.Millisecond, x.c.Close)
	defer timer.Stop()
	owner, err := xproto.GetSelectionOwner(x.c, x.clipboard).Reply()
	if err != nil || owner.Owner == 0 || uint32(owner.Owner)&^x.mask == 0 {
		return nil
	}
	if h := d.held; h != nil && h.win == owner.Owner {
		return h.data
	}
	read := func(target xproto.Atom, limit int) clipValue {
		v, err := x.read(target, limit)
		if errors.Is(err, errClipLimit) {
			d.log.Warn("desktop clipboard limit exceeded; skipping backup", "maxBytes", clipLimit, "maxTargets", 64)
		}
		return v
	}
	p := read(x.targets, 64*4)
	if p.typ != xproto.AtomAtom || p.format != 32 {
		return nil
	}
	data := clipData{}
	// 先检查所有标记，再向应用请求数据。元操作不是可持久提供的格式。
	targets := bytes.Join(p.parts, nil)
	for i := 0; i < len(targets); i += 4 {
		a := xproto.Atom(xgb.Get32(targets[i:]))
		r, err := xproto.GetAtomName(x.c, a).Reply()
		if err != nil {
			return nil
		}
		switch strings.ToLower(r.Name) {
		case "x-kde-passwordmanagerhint", "application/x-kde-passwordmanagerhint", "application/x-keepassxc",
			"application/x-secret", "application/x-password", "application/x-qt-windows-mime;value=\"excludeclipboardcontentfrommonitorprocessing\"":
			return nil
		case "targets", "timestamp", "multiple", "save_targets", "delete", "insert_selection", "insert_property", "length", "list_length":
			continue
		}
		data[a] = clipValue{}
	}
	left := clipLimit
	for a := range data {
		v := read(a, left)
		if v.typ == 0 {
			return nil
		}
		left -= v.size()
		data[a] = v
	}
	end, err := xproto.GetSelectionOwner(x.c, x.clipboard).Reply()
	if err != nil || end.Owner != owner.Owner {
		return nil
	}
	return data
}

// Xvnc 的选择窗口由 X 服务器自身分配（客户端号 0）。普通应用的窗口
// 总有非零的客户端号；没有所有者也不回填，尊重应用主动清空。
func (x *selection) vncOwns() bool {
	r, err := xproto.GetSelectionOwner(x.c, x.clipboard).Reply()
	return err == nil && r.Owner != 0 && uint32(r.Owner)&^x.mask == 0
}

func (x *selection) claim(d *desktop, data clipData, restore bool) bool {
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
	if err := xproto.SetSelectionOwnerChecked(x.c, x.win, x.clipboard, xproto.TimeCurrentTime).Check(); err != nil {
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
	targets := make([]byte, 4*(len(x.data)+1))
	xgb.Put32(targets, uint32(x.targets))
	i := 4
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
		c, err := (&xwm{sock: x.sock}).dial()
		if err != nil {
			return
		}
		defer c.Close()
		timer := time.AfterFunc(5*time.Second, c.Close)
		defer timer.Stop()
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
