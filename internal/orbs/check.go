package orbs

import (
	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/link"
)

// 「换人查」的检查环境（orbs.check_only）是一次性的：里面是主人改动的副本，检查的 agent 有终端，可以随便跑测试，但不能经
// Oryn 碰到主人的其他东西。这些路都在控制面这一侧关掉，不依赖提示词和 orb 内的设置：
//   - 控制面方法与流只放行下面两张表（不能给别的线程发消息、部署 box、写文件库与待办、连 SSH 主机、开沙箱）；
//   - 出站代理拒绝用 Oryn 连的 GitHub 推送与写入（egress.ThreadGates.CheckOnly），不接记忆；
//   - 不下发 SSH 主机与 MCP 服务器（SetupSource.Plan）。
//
// 环境没有断网，项目的环境变量与密钥也全给（主人定的）：用这些密钥直连外部服务（包括拿部署密钥推送）拦不住，只由提示词约束。

// CodeCheckRestricted 是检查环境的 link 发来不放行的 ctl 请求时回的错误码。
const CodeCheckRestricted = "check_restricted"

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
