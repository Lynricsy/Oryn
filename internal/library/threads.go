package library

import (
	"context"
	"errors"
	"path"
	"slices"
	"strings"

	"github.com/Lynricsy/Oryn/internal/embedref"
	"github.com/Lynricsy/Oryn/internal/store/db"
	"github.com/Lynricsy/Oryn/internal/threads"
)

// ThreadFiles 把文件库适配为 threads.LibraryFiles：助手对话的消息（orynFiles）与新建对话的首条消息引用库里的文件；
// 协调线程启动 agent 之前与消息引用文件之后，经 Sync 把文件库同步进协调宿主（Sync 为 nil 时不同步）。
type ThreadFiles struct {
	S    *Service
	Sync *Syncer
}

var _ threads.LibraryFiles = ThreadFiles{}

// SnapshotSource 只认本对话可见且已绑定的文件。目标仅用于查库和精确比对，绝不作为宿主机路径打开。
func (a ThreadFiles) SnapshotSource(ctx context.Context, threadID, target string) (threads.LibrarySource, error) {
	id := path.Base(path.Dir(target))
	if !ValidID(id) {
		return threads.LibrarySource{}, ErrInvalid
	}
	f, err := a.S.Get(ctx, id)
	if err != nil {
		return threads.LibrarySource{}, err
	}
	if !f.Bound || !f.VisibleTo(threadID) || !names(target, SandboxPath(f)) {
		return threads.LibrarySource{}, ErrForbidden
	}
	return a.source(f), nil
}

// names 报告 target 是不是 want 这个沙箱路径（原样，或 URL 编码过一次）。
func names(target, want string) bool {
	return strings.HasPrefix(target, "~/library/") && slices.Contains(embedref.Paths(target), want)
}

// ReplySource 判断对话 threadID 的回复能否显示 target 指的文件，能则给出控制面上的字节来源。target 只用来取出文件 id
// 与核对写法，从不当作路径打开；能不能显示由文件归属决定（VisibleTo），与路径里写的是哪个对话无关。
//
// 认两种写法：共享时的 ~/library/shared/<id>/<name> 与所属对话的 ~/library/threads/<threadId>/<id>/<name>——文件的共享
// 状态会变，附件块给出的旧写法要继续认；路径可以是 URL 编码过一次的。其余写法（`..`、绝对路径、file:）、不存在的与没有权限的一律
// ok=false，不区分原因；err 只表示查库失败。
func (a ThreadFiles) ReplySource(ctx context.Context, threadID, target string) (threads.LibrarySource, bool, error) {
	f, err := a.S.Visible(ctx, threadID, path.Base(path.Dir(target)))
	if errors.Is(err, ErrNotFound) {
		return threads.LibrarySource{}, false, nil
	}
	if err != nil {
		return threads.LibrarySource{}, false, err
	}
	if !f.Bound || (!names(target, sharedPath(f)) && (f.ThreadID == "" || !names(target, conversationPath(f)))) {
		return threads.LibrarySource{}, false, nil
	}
	return a.source(f), true, nil
}

func (a ThreadFiles) source(f File) threads.LibrarySource {
	return threads.LibrarySource{Path: a.S.path(f.ID), SHA256: f.Sha256, Size: f.Size, SourceThreadID: f.SourceThreadID}
}

// BindTx 在 q 的事务里把文件绑定到对话，按 ids 顺序返回附件块要列出的文件（Path 为沙箱内路径）。
// 业务错误转成 *threads.Error（not_found / invalid）。
func (a ThreadFiles) BindTx(ctx context.Context, q *db.Queries, threadID string, ids []string) ([]threads.DeliveredAttachment, error) {
	files, err := a.S.BindTx(ctx, q, threadID, ids)
	switch {
	case errors.Is(err, ErrNotFound), errors.Is(err, ErrThreadNotFound):
		return nil, &threads.Error{Code: "not_found", Message: err.Error()}
	case errors.Is(err, ErrForbidden), errors.Is(err, ErrInvalid):
		return nil, &threads.Error{Code: "invalid", Message: err.Error()}
	case err != nil:
		return nil, err
	}
	out := make([]threads.DeliveredAttachment, len(files))
	for i, f := range files {
		out[i] = threads.DeliveredAttachment{ID: f.ID, Name: f.Name, Mime: f.Mime, Path: SandboxPath(f), Size: f.Size}
	}
	return out, nil
}

// RevokeHost 中止旧清单，让打码后的文件不再继续推送。
func (a ThreadFiles) RevokeHost() {
	if a.Sync != nil {
		a.Sync.revoke()
	}
}

// SyncHost 把文件库同步进协调宿主 orbID（宿主不支持文件库时什么也不做）。
func (a ThreadFiles) SyncHost(ctx context.Context, orbID string) error {
	if a.Sync == nil {
		return nil
	}
	return a.Sync.Sync(ctx, orbID)
}
