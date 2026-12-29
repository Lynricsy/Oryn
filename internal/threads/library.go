package threads

import (
	"context"
	"encoding/json"
	"log/slog"
	"time"

	"github.com/Lynricsy/Oryn/internal/store/db"
)

// orynFilesKey 是客户端在助手对话的 prompt / steer / follow_up / abort_and_prompt 帧上引用文件库文件（afl_ id）的
// Oryn 扩展字段（M13 计划 4.2）：控制面删除它（omp 永远看不到），把文件绑定到本对话，并在 message 末尾追加
// 沙箱路径的附件块（格式同 orynAttachments 的附件块，前端据此渲染附件芯片）。
const orynFilesKey = "orynFiles"

// LibrarySource 是控制面上已校验可见范围的只读库文件，内容和摘要自入库起不变。
type LibrarySource struct {
	Path, SHA256 string
	Size         int64
	// SourceThreadID 是文件取自哪个工作线程；主人上传的为空。
	SourceThreadID string
}

// LibraryFiles 是全局助手文件库（internal/library 的 ThreadFiles 实现）。
type LibraryFiles interface {
	// SnapshotSource 解析发言里的文件库路径，只允许本对话的文件和共享文件。
	SnapshotSource(ctx context.Context, threadID, target string) (LibrarySource, error)
	// ReplySource 判断对话 threadID 的回复能否显示 target 指的文件（Space 协调者与研究员正文里的媒体）。不能显示时 ok=false，
	// 不说明原因；err 只表示查库失败。
	ReplySource(ctx context.Context, threadID, target string) (src LibrarySource, ok bool, err error)
	// BindTx 在 q 的事务里把文件绑定到助手对话，按 ids 顺序返回附件块要列出的文件（Path 为协调宿主沙箱内的路径）。
	// 业务错误为 *Error。
	BindTx(ctx context.Context, q *db.Queries, threadID string, ids []string) ([]DeliveredAttachment, error)
	// RevokeHost 在打码事务提交后中止仍可发送原图的旧清单。
	RevokeHost()
	// SyncHost 把文件库同步进协调宿主 orbID（M13 4.3）：协调线程每次 agent.start 之前、助手消息引用文件之后调用，
	// 让 agent 读得到附件块里的路径。宿主不支持文件库时什么也不做。
	SyncHost(ctx context.Context, orbID string) error
}

// SetLibrary 设置文件库；须在服务对外可用之前调用。
func (s *Service) SetLibrary(l LibraryFiles) { s.lib = l }

// libraryBlockTx 在 q 的事务里把文件绑定到助手对话 threadID，并把附件块追加到帧的 message 末尾。
func (s *Service) libraryBlockTx(ctx context.Context, q *db.Queries, threadID string, frame []byte, ids []string) ([]byte, error) {
	if s.lib == nil {
		return nil, errf("invalid", "library files are not supported")
	}
	if err := CheckWithheld(ctx, q, threadID, ids); err != nil {
		return nil, err
	}
	d, err := s.lib.BindTx(ctx, q, threadID, ids)
	if err != nil {
		return nil, err
	}
	out, err := appendMessage(frame, attachmentBlock(d))
	if err != nil {
		return nil, errf(RouteInvalidFrame, err.Error())
	}
	return out, nil
}

// withLibraryFiles 处理协调线程客户端命令上的 orynFiles：全局助手对话与 Space 的协调对话（M52）接受，两者跑在同一台
// 协调宿主上，文件库同步到同一处。
func (s *Service) withLibraryFiles(ctx context.Context, t *thread, frame json.RawMessage, ids []string) (json.RawMessage, error) {
	if t.kind != KindAssistant && t.kind != KindSpace {
		return nil, errf(CodeCoordinatorRestricted, "only assistant and Space conversations accept "+orynFilesKey)
	}
	var out []byte
	err := s.st.Tx(ctx, func(q *db.Queries) error {
		var err error
		out, err = s.libraryBlockTx(ctx, q, t.id, frame, ids)
		return err
	})
	if err != nil {
		return nil, asThreadErr(err)
	}
	t.mu.Lock()
	orbID := t.orbID
	t.mu.Unlock()
	s.waitForLibrary(ctx, t.id, orbID, attachmentSyncWait)
	return out, nil
}

const attachmentSyncWait = 5 * time.Second

// 到点只结束投递方的等待，文件库继续同步和重试。
func (s *Service) waitForLibrary(ctx context.Context, threadID, orbID string, limit time.Duration) {
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	if err := s.lib.SyncHost(ctx, orbID); err != nil {
		slog.Debug("threads: 文件库尚未同步完成，继续投递", "thread", threadID, "orb", orbID, "err", err)
	}
}
