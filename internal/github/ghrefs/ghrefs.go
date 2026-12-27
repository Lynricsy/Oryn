// Package ghrefs 是仓库各分支在 GitHub 上此刻的样子（*github.Service 查，internal/repos 用）。
package ghrefs

// Snapshot 是一个仓库的全部分支。
type Snapshot struct {
	RepoID    string // GraphQL node id
	Login     string // 用来查和删的 GitHub 账号
	CanPush   bool   // 这个账号能不能删、建分支；仓库归档后谁也不能
	Default   string // GitHub 上的默认分支
	Branches  []Branch
	Truncated bool // 分支太多，只有最近有提交的那些
}

// Branch 是一个分支与从它开出的 PR（新的在前）。
type Branch struct {
	Name, SHA string
	Protected bool // 受分支保护或规则集约束
	Target    bool // 有开着的 PR 要合进它
	Open      bool // 有从它开出的、还开着的 PR
	Pulls     []Pull
}

// Now 是一个分支此刻的样子。
type Now struct {
	RepoID  string // 查到的是哪个仓库
	SHA     string // 空 = 没有这个分支
	Open    bool   // 有从它开出的、还开着的 PR
	Target  bool   // 有开着的 PR 要合进它
	CanPush bool
}

// Pull 是从本仓库的分支开出的 PR。
type Pull struct {
	Number     int
	Title, URL string
	State      string // open | closed | merged
	Draft      bool
	Base       string // 目标分支
	HeadSHA    string // PR 的头提交；合并后不再跟着分支动
	MergedAt   int64  // 毫秒；没合并时为 0
}

// Result 是移动一个分支（删除、重建）的结果。
type Result string

const (
	Done    Result = "done"    // 分支已经是要的样子
	Moved   Result = "moved"   // 分支指着别的提交，没动它
	Gone    Result = "gone"    // 要删的分支已经不在了
	Missing Result = "missing" // 要重建的提交在 GitHub 上找不到了
	Denied  Result = "denied"  // 账号没有写权限
	Ruled   Result = "ruled"   // 仓库的规则不让
)
