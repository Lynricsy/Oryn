package threads

import (
	"context"
	"io"
	"log/slog"
	"os"
	"path/filepath"

	"github.com/Lynricsy/Oryn/internal/store/db"
)

// RebuildCoordinatorHome 在协调 orb 的主目录不见时，用控制面的记录把它上面各对话的会话与图片写进 home（一个还没启用的新目录）。
// 主目录里没有工作区，会话写回之后对话就能照常接着说；不写回的话 agent 会从空会话开始，忘掉以前的内容，也没有任何提示。
func (s *Service) RebuildCoordinatorHome(ctx context.Context, orbID, home string) error {
	rows, err := s.st.Q.ListThreadsByOrb(ctx, &orbID)
	if err != nil {
		return err
	}
	tids := make([]string, len(rows))
	for i, r := range rows {
		tids[i] = r.ID
	}
	files := 0
	err = s.eachSession(ctx, tids, func(name string, _ int64) (io.WriteCloser, error) {
		files++
		return createFile(filepath.Join(home, ".oryn", "threads", filepath.FromSlash(name)))
	})
	if err != nil || files == 0 {
		return err
	}
	for _, id := range tids {
		shas, err := s.st.Reader().ListThreadBlobs(ctx, id)
		if err != nil {
			return err
		}
		for _, sha := range shas {
			if err := s.copyBlob(sha, filepath.Join(home, ".omp", "state", "omp", "blobs", sha)); err != nil {
				slog.Warn("threads: 补回协调对话的图片失败", "thread", id, "sha256", sha, "err", err)
			}
		}
	}
	if err := s.st.Tx(ctx, func(q *db.Queries) error { return renewCursorsTx(ctx, q, rows) }); err != nil {
		return err
	}
	slog.Warn("threads: 协调宿主的主目录不见了，已按记录写回会话", "orb", orbID, "threads", len(tids), "files", files)
	return nil
}

func createFile(p string) (*os.File, error) {
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return nil, err
	}
	return os.OpenFile(p, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
}

func (s *Service) copyBlob(sha, dst string) error {
	if _, err := os.Stat(dst); err == nil {
		return nil // 几个对话引用了同一张
	}
	src, err := os.Open(s.BlobPath(sha))
	if err != nil {
		return err
	}
	defer src.Close()
	f, err := createFile(dst)
	if err != nil {
		return err
	}
	if _, err := io.Copy(f, src); err != nil {
		_ = f.Close()
		_ = os.Remove(dst)
		return err
	}
	return f.Close()
}
