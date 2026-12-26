package store

import "github.com/Lynricsy/Oryn/internal/store/db"

// OrbCallerDenied 判断线程 t 能不能从 orbID 这台 orb 里执行 oryn 命令：能则返回空串，否则是给调用方看的原因。线程须是属于这台 orb 的
// 工作线程；已归档的只在它的一轮还没结束时可以（归档不打断正在跑的一轮，回报、登记待办这时仍要送得出去）。
func OrbCallerDenied(t db.Thread, orbID string) string {
	switch {
	case t.Kind != "work" || t.OrbID == nil || *t.OrbID != orbID:
		return "calling thread does not belong to this orb"
	case t.ArchivedAt != nil && t.State != "working" && t.State != "awaiting_input":
		return "calling thread is archived and has no turn running; ask the owner to unarchive it"
	}
	return ""
}
