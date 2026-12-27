package orbdrt

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"time"

	"github.com/Lynricsy/Oryn/internal/gitindex"
)

// 刚克隆或刚恢复的仓库，真实索引里记的 stat 与磁盘对不上，git 每次都要重读全部文件才知道没改；而我们不能替用户刷新它。
// 所以每个仓库另留一份刷新过的副本：内容与真实索引相同，只是 stat 是新的，下一次拍摄从它开始。真实索引只要有一个字节
// 不同（暂存、提交、切分支、git 自己刷新）或正被锁着，就不用它，照旧从真实索引开始，因此暂存区、标志位和被忽略但已跟踪的
// 文件都不必另行对齐。
type turnIndexes struct {
	mu   sync.Mutex
	kept map[string]keptIndex // 键是仓库根目录；只在内存里，orbd 重启后第一次拍摄重建
}

// keptIndex 是一份副本的来历：from 是刷新前真实索引的内容，sum 是副本自己的内容。
type keptIndex struct{ from, sum [sha256.Size]byte }

// keptIndexArgs：git 比较 stat 时必须看 ctime，改完内容又把修改时间改回去的文件才认得出来，不管仓库怎么配置。
var keptIndexArgs = []string{"-c", "core.trustctime=true", "-c", "core.checkStat=default"}

const turnIndexPrefix = "turn-index-"

func (r *Runtime) turnIndexPath(top string) string {
	sum := sha256.Sum256([]byte(top))
	return filepath.Join(r.tmpDir(), turnIndexPrefix+hex.EncodeToString(sum[:8]))
}

// useTurnIndex 把 idx（真实索引 src 的副本，内容的校验为 from）换成留着的那一份；没有、来历不同、读出来不对或 src 正被
// 锁着时不动它，返回假。
func (r *Runtime) useTurnIndex(top, src, idx string, from [sha256.Size]byte) bool {
	if _, err := os.Lstat(src + ".lock"); !errors.Is(err, os.ErrNotExist) {
		return false
	}
	r.turnIndexes.mu.Lock()
	kept, ok := r.turnIndexes.kept[top]
	r.turnIndexes.mu.Unlock()
	if !ok || kept.from != from {
		return false
	}
	tmp := idx + ".kept"
	if gitindex.Copy(r.turnIndexPath(top), tmp) != nil {
		return false
	}
	b, err := os.ReadFile(tmp)
	return err == nil && sha256.Sum256(b) == kept.sum && os.Rename(tmp, idx) == nil
}

// keepTurnIndex 留下 git 从 began 起刷新过的 idx，orig 是刷新前真实索引的内容。git 只比较到秒：有条目的 ctime 落在这一秒里，
// 同一秒的下一次改动就可能看不出来，这时不留，下一次再说。Windows 的 git 把创建时间当 ctime，看不出改动，也不留。
// 稀疏检出与拆分索引不留：前者的标志会随磁盘上有没有文件而变，后者还有一部分内容在另一个文件里。
func (r *Runtime) keepTurnIndex(top, idx string, orig []byte, began time.Time) {
	if runtime.GOOS == "windows" {
		return
	}
	if info, err := gitindex.Inspect(orig); err != nil || info.SkipWorktree || info.Split {
		return
	}
	b, err := os.ReadFile(idx)
	if err != nil {
		return
	}
	info, err := gitindex.Inspect(b)
	// 文件时间取自内核的粗粒度时钟，会比 began 用的时钟略晚更新
	if err != nil || info.Newest >= began.Add(-100*time.Millisecond).Unix() {
		return
	}
	// 硬链接省去再写一份：git 改索引是写新文件再改名，不会就地改这一份
	tmp := idx + ".keep"
	if os.Link(idx, tmp) != nil {
		return
	}
	r.turnIndexes.mu.Lock()
	defer r.turnIndexes.mu.Unlock()
	if os.Rename(tmp, r.turnIndexPath(top)) != nil {
		return
	}
	if r.turnIndexes.kept == nil {
		r.turnIndexes.kept = map[string]keptIndex{}
	}
	r.turnIndexes.kept[top] = keptIndex{from: sha256.Sum256(orig), sum: sha256.Sum256(b)}
}
