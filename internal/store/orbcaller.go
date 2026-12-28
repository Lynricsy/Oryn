package store

import "github.com/Lynricsy/Oryn/internal/store/db"

// ArchivedAndDone 报告线程已归档、且没有一轮还在跑。归档不打断正在跑的一轮：这一轮结束之前，它照常用 orb 内的命令和工具，名下的
// 沙箱也留着。
func ArchivedAndDone(t db.Thread) bool {
	return t.ArchivedAt != nil && t.State != "working" && t.State != "awaiting_input"
}

// OrbCallerDenied 判断线程 t 能不能从 orbID 这台 orb 里执行 oryn 命令、使用控制面的工具：能则返回空串，否则是给调用方看的原因。
// 线程须是属于这台 orb 的工作线程；已归档的只在它的一轮还没结束时可以。
func OrbCallerDenied(t db.Thread, orbID string) string {
	switch {
	case t.Kind != "work" || t.OrbID == nil || *t.OrbID != orbID:
		return "calling thread does not belong to this orb"
	case ArchivedAndDone(t):
		return "calling thread is archived and has no turn running; ask the owner to unarchive it"
	}
	return ""
}
