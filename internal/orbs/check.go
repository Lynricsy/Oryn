package orbs

import (
	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/link"
)

// 「换人查」的检查环境（orbs.check_only）是一次性的：里面是主人改动的副本，检查的 agent 有终端，可以随便跑测试，但不能碰到
// 主人的其他东西。能改到别处的路都在控制面这一侧关掉，不依赖提示词和 orb 内的设置：
//   - 控制面方法与流只放行下面两张表（不能给别的线程发消息、部署 box、写文件库与待办、连 SSH 主机、开沙箱）；
//   - 出站代理拒绝一切 git 推送与 GitHub 写操作（egress.ThreadGates.ReadOnly），不接记忆；
//   - 不下发 SSH 主机与 MCP 服务器（SetupSource.Plan）。

// CodeCheckReadOnly 是检查环境的 link 发来不放行的 ctl 请求时回的错误码。
const CodeCheckReadOnly = "check_read_only"

// FeatureSyncApply：/sync/apply（把别的环境的改动放进新环境）。
const FeatureSyncApply = "sync-apply"

var (
	checkRequests = map[string]bool{
		string(apigen.MethodEntriesCursors): true,
		string(apigen.MethodEntriesAppend):  true,
	}
	// egress 不经这张表，见 serveEgress。
	checkStreams = map[string]bool{
		link.StreamAgent: true,
		link.StreamBlob:  true,
	}
)
