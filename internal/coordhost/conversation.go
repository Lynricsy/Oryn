package coordhost

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"os"

	"github.com/Lynricsy/Oryn/internal/ids"
)

// ConversationDeleted 在线程行删除提交后调用。离线时不用唤醒，下一次拉起时统一补删。
func (h *Host) ConversationDeleted(id string) {
	if !ids.IsThread(id) {
		return
	}
	h.mu.Lock()
	var orbID string
	for _, c := range h.children {
		if c.alive() && c.linkUp() {
			orbID = c.orbID
			break
		}
	}
	h.mu.Unlock()
	if orbID != "" {
		h.pruneConversations(context.Background(), orbID, id)
	}
}

// 只进入宿主创建的目录，不跟随替代任何一级目录的链接。
func (h *Host) conversationRoot(orbID string) (*os.Root, error) {
	root, err := os.OpenRoot(h.cfg.Dir)
	if err != nil {
		return nil, err
	}
	for _, part := range []string{"homes", orbID, ".oryn", "coordinator", "homes"} {
		info, err := root.Lstat(part)
		if err != nil || !info.IsDir() {
			root.Close()
			if err == nil {
				err = fmt.Errorf("%s is not a directory", part)
			}
			return nil, err
		}
		next, err := root.OpenRoot(part)
		root.Close()
		if err != nil {
			return nil, err
		}
		root = next
	}
	return root, nil
}

// only 为空时补删。先读完目录，再查包含归档和隐藏对话的清单；缺席不等于已删，
// 还要逐个按主键确认。清单不全或读库失败时，整轮保留，下一次启动重新核对。
func (h *Host) pruneConversations(ctx context.Context, orbID, only string) {
	if !validOrbID(orbID) {
		return
	}
	root, err := h.conversationRoot(orbID)
	if errors.Is(err, fs.ErrNotExist) {
		return
	}
	if err == nil {
		defer root.Close()
		err = h.removeOrphans(ctx, root, orbID, only)
	}
	if err != nil {
		h.log.Warn("未清完已删除对话的私有目录，下次启动时重试", "orb", orbID, "err", err)
	}
}

func (h *Host) removeOrphans(ctx context.Context, root *os.Root, orbID, only string) error {
	q := h.st.Reader()
	candidates := []string{only}
	if only == "" {
		entries, err := fs.ReadDir(root.FS(), ".")
		if err != nil {
			return err
		}
		live, err := q.ListThreadIDsByOrb(ctx, &orbID)
		if err != nil {
			return err
		}
		keep := make(map[string]bool, len(live))
		for _, id := range live {
			keep[id] = true
		}
		candidates = nil
		for _, entry := range entries {
			if id := entry.Name(); entry.IsDir() && ids.IsThread(id) && !keep[id] {
				candidates = append(candidates, id)
			}
		}
	} else {
		info, err := root.Lstat(only)
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err != nil || !info.IsDir() {
			return err
		}
	}
	for _, id := range candidates {
		if _, err := q.GetThread(ctx, id); !errors.Is(err, sql.ErrNoRows) {
			if err == nil {
				return fmt.Errorf("thread %s still exists", id)
			}
			return err
		}
	}
	for _, id := range candidates {
		// id 是直接子目录。RemoveAll 只删除内部链接本身，不跨进原件。
		if err := root.RemoveAll(id); err != nil {
			return err
		}
	}
	return nil
}
