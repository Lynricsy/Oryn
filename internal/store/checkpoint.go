package store

import (
	"context"
	"database/sql"
	"fmt"
	"log/slog"
	"net/url"
	"time"
)

// checkpoint 把 WAL 里的页写回主库，前后要对 WAL 与主库各 fsync 一次。SQLite 默认由提交时发现 WAL 超过 1000 页的连接
// 顺带做，也就是唯一的写连接：磁盘停顿时它卡在 fsync 上，全部写入跟着排队。这里改由一条独立连接在后台做，写连接只追加 WAL。
//
// 写连接仍有一次 fsync 免不了：WAL 全部写回后，下一次写入从头复用文件，要先同步新的文件头（断电时防止新旧帧混淆）。
// 所以攒到 checkpointPages 才写回，减少复用次数。
//
// 代价：synchronous=NORMAL 下提交不 fsync，WAL 到写回时才同步。掉电或内核崩溃时，上次同步之后已提交的写入可能丢失（库仍然
// 一致；只是进程崩溃不会丢），checkpointPages 越大，可能丢的越多。
const (
	// checkpointEvery 是查看 WAL 长度的间隔。
	checkpointEvery = time.Second
	// checkpointPages 是开始写回的 WAL 页数（每页 4 KiB，合 16 MiB）。
	checkpointPages = 4096
	// writerCheckpointPages 是写连接开始自己尝试 checkpoint 的页数（合 64 MiB，同 journal_size_limit）：后台没有在跑时的
	// 兜底，不是 WAL 的上限。这次尝试同样是 PASSIVE：长读事务会挡住写回与复用，后台正在写回时它直接跳过，WAL 会继续变大。
	writerCheckpointPages = 16384
	// checkpointSlow 是值得记一条日志的耗时：正常在几十毫秒内，超过说明磁盘在停顿。
	checkpointSlow = 5 * time.Second
)

// checkpointer 在自己的连接上定期写回 WAL。
type checkpointer struct {
	db     *sql.DB
	cancel context.CancelFunc
	done   chan struct{}
}

// startCheckpointer 打开连接并开始后台写回；every 是查看间隔。连接在第一次查看时才真正建立。
func startCheckpointer(path string, every time.Duration) (*checkpointer, error) {
	conn, err := sql.Open("sqlite", checkpointDSN(path))
	if err != nil {
		return nil, fmt.Errorf("打开 checkpoint 连接 %s: %w", path, err)
	}
	conn.SetMaxOpenConns(1)
	ctx, cancel := context.WithCancel(context.Background())
	c := &checkpointer{db: conn, cancel: cancel, done: make(chan struct{})}
	go c.run(ctx, every)
	return c, nil
}

// checkpointDSN 是 checkpoint 连接的连接串。写回时的 fsync 由这条连接的 synchronous 决定，须与写连接一致。
func checkpointDSN(path string) string {
	q := url.Values{}
	q.Add("_pragma", "synchronous(NORMAL)")
	return "file:" + path + "?" + q.Encode()
}

func (c *checkpointer) run(ctx context.Context, every time.Duration) {
	defer close(c.done)
	t := time.NewTicker(every)
	defer t.Stop()
	failing := false
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		err := c.step(ctx)
		if ctx.Err() != nil {
			return
		}
		if err != nil && !failing {
			slog.Warn("写回 WAL 失败，稍后重试（连续失败只记一次）", "err", err)
		}
		failing = err != nil
	}
}

// step 在 WAL 够长且还有没写回的页时写回一次。写回期间写连接可能又追加了页，这时 WAL 还不能从头复用，下一次接着写回。
func (c *checkpointer) step(ctx context.Context) error {
	pages, done, err := walCheckpoint(ctx, c.db, "NOOP")
	if err != nil || pages < checkpointPages || done == pages {
		return err
	}
	start := time.Now()
	pages, done, err = walCheckpoint(ctx, c.db, "PASSIVE")
	if took := time.Since(start); err == nil && took >= checkpointSlow {
		slog.Warn("写回 WAL 耗时过长，磁盘可能在停顿", "duration", took, "wal_pages", pages, "written_pages", done)
	}
	return err
}

// walCheckpoint 执行 `PRAGMA wal_checkpoint(<mode>)`，返回 WAL 的页数与其中已写回主库的页数。NOOP 只查看；PASSIVE 写回但不等
// 任何读写者，也不挡住它们。
func walCheckpoint(ctx context.Context, conn *sql.DB, mode string) (pages, done int, err error) {
	var busy int
	err = conn.QueryRowContext(ctx, "PRAGMA wal_checkpoint("+mode+")").Scan(&busy, &pages, &done)
	return pages, done, err
}

// close 停止后台写回并关闭连接；正在进行的写回会被打断，剩下的由最后关闭的写连接完成。
func (c *checkpointer) close() error {
	c.cancel()
	<-c.done
	return c.db.Close()
}
