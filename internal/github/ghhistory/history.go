// Package ghhistory 是「已经合入的 PR」与「已经跑完的检查」的数据形状：internal/github 取回来，internal/repos 存下来并汇总。
// 单独成包，因为两边互不依赖。JSON 标签同时是缓存文件的格式。
package ghhistory

// Pull 是一个已经合入的 PR 经过的几个时刻（毫秒）。
type Pull struct {
	Number int    `json:"n"`
	Branch string `json:"b"`
	Opened int64  `json:"o"`
	First  int64  `json:"f"` // 第一个提交
	Pushed int64  `json:"p"` // 最后一个提交
	// Checked 是最后一个提交的检查全部跑完的时刻；没有检查时为 0
	Checked int64 `json:"c,omitempty"`
	Merged  int64 `json:"m"`
}

// Run 是一次跑完的 Actions 工作流；Attempt 大于 1 说明重跑过。
type Run struct {
	ID      int64  `json:"i"`
	Attempt int    `json:"a"`
	Branch  string `json:"b"`
	At      int64  `json:"t"` // 开始的时刻（毫秒）
	Jobs    []Job  `json:"j"`
}

// Job 是一次运行里的一项检查，只收成功和失败的；重跑过的每次各一条。
type Job struct {
	Name    string `json:"n"`
	Attempt int    `json:"a"`
	Failed  bool   `json:"x,omitempty"`
	Seconds int    `json:"s"`
}
