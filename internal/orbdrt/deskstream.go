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
// 绝不退回别的屏。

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
		s, err := r.desk.set.ensure(ctx, id)
		cancel()
		if err != nil {
			reject(deskScreenUnavailable, err.Error())
			return
		}
		d = s
	}
	if !d.isDisplayReady() {
		reject(deskDisplayUnavailable, "the desktop display is not ready")
		return
	}
	conn, err := net.DialTimeout("unix", d.sockPath(), portalDialTimeout)
	if err != nil {
		reject(deskFailed, err.Error())
		return
	}
	if !r.writeReplyLine(st, apigen.LinkDeskReply{Ok: true}) {
		_ = conn.Close()
		_ = st.Close()
		return
	}
	// 观看者计数驱动「观看者全部断开即自动交还控制」（deskcontrol.go）
	d.viewerJoined()
	defer d.viewerLeft()
	pipePortal(st, conn)
}
