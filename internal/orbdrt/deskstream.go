package orbdrt

import (
	"context"
	"net"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/link"
)

// desk 流（M8 计划 2.5）：控制面为每个桌面观看者打开一条 `desk` 流，orbd 先回一行 LinkDeskReply，
// ok=true 之后把流与 Xvnc 的 unix socket（main 为 $HOME/.oryn/vnc.sock）对接，流上是原始 RFB 字节。
// M45：流头的 screen 选屏（空 = main）；非 main 屏不存在或已 park 时先 ensure，失败回 screen_unavailable，
// 绝不退回别的屏。观看者在对接 Xvnc 之前登记，与「是否已置 parked」的检查同在这块屏的 mu 里：撞上正在 park 的屏
// 就等 park 拆完重新拉起，不对接将被杀的 Xvnc。

// desk 应答的错误码（docs/protocol.md「M8」「M45」）。
const (
	deskDisplayUnavailable = "display_unavailable"
	deskFailed             = "failed"
	deskScreenUnavailable  = "screen_unavailable"
)

func (r *Runtime) serveDesk(st *link.Stream) {
	reject := func(code, msg string) {
		r.writeReplyLine(st, apigen.LinkDeskReply{Ok: false, Code: new(code), Message: new(msg)})
		_ = st.Close()
	}
	d := r.desk
	if id := st.Header.Screen; id != "" && id != mainScreen {
		if !validScreenID(id) {
			reject(deskScreenUnavailable, "invalid screen id "+id)
			return
		}
		ctx, cancel := context.WithTimeout(r.ctx, screenEnsureWait)
		s, err := r.desk.set.ensureActive(ctx, id, (*desktop).viewerJoin)
		cancel()
		if err != nil {
			reject(deskScreenUnavailable, err.Error())
			return
		}
		d = s
	} else {
		d.viewerJoin() // main 从不 park
	}
	// 观看者计数驱动「观看者全部断开即自动交还控制」（deskcontrol.go）；没对接上就撤销登记。
	if !d.isDisplayReady() {
		d.viewerUndo()
		reject(deskDisplayUnavailable, "the desktop display is not ready")
		return
	}
	conn, err := net.DialTimeout("unix", d.sockPath(), portalDialTimeout)
	if err != nil {
		d.viewerUndo()
		reject(deskFailed, err.Error())
		return
	}
	reply := apigen.LinkDeskReply{Ok: true}
	if st.Header.Clipboard {
		reply.Clipboard = new(true)
		d.mu.Lock()
		reply.DisplayID = new(d.displayID)
		d.mu.Unlock()
		conn = &deskInput{Conn: conn, desk: d, sock: d.xSocket()}
	}
	if !r.writeReplyLine(st, reply) {
		d.viewerUndo()
		_ = conn.Close()
		_ = st.Close()
		return
	}
	defer d.viewerLeft()
	pipePortal(st, conn)
}
