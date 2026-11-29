package share

import (
	"container/list"
	"sync"
)

// 分支索引缓存。实时分享的范围要读线程全部主会话链接（seq/file/id/parent/type）再算活动分支，快照要读固化的条目集合；
// 以前每个请求（每翻一页、每个 WS 补发、每次授权图片）都重算一遍，长会话下多人打开或翻页就反复全表扫描并各持一份。
// 分支只由（线程、转录版本、last_seq、叶子）决定，快照只由分享决定：按这个版本键缓存算好的索引，命中即复用，
// 同一键的并发未命中只算一次；按总 seq 数与条目数做 LRU，内存有上限。缓存的索引只读，各请求共享。
const (
	branchCacheMaxSeqs    = 1 << 20
	branchCacheMaxEntries = 256
)

// branchIndex 是算好的分支：branch 按分支顺序，sorted 按 seq 升序；digest 仅快照（seq → 创建时原始 payload 的 SHA-256）。
type branchIndex struct {
	branch []int64
	sorted []int64
	digest map[int64][]byte
}

func (b *branchIndex) size() int { return len(b.branch) + 1 }

type branchCall struct {
	done chan struct{}
	idx  *branchIndex
	err  error
}

type branchCache struct {
	mu       sync.Mutex
	maxSeqs  int
	maxItems int
	seqs     int
	lru      *list.List // 元素为 *branchItem，最近使用的在前
	items    map[string]*list.Element
	calls    map[string]*branchCall
	// builds 记录实际计算的次数（测试断言复用）。
	builds int
}

type branchItem struct {
	key string
	idx *branchIndex
}

func newBranchCache(maxSeqs, maxItems int) *branchCache {
	return &branchCache{maxSeqs: maxSeqs, maxItems: maxItems, lru: list.New(), items: map[string]*list.Element{}, calls: map[string]*branchCall{}}
}

// get 返回 key 的索引：命中直接返回；未命中时同一 key 只有一个调用方执行 build，其余等它的结果。
// 出错不缓存。超过单条预算（比整个缓存还大）的索引照常返回但不缓存。
func (c *branchCache) get(key string, build func() (*branchIndex, error)) (*branchIndex, error) {
	c.mu.Lock()
	if el, ok := c.items[key]; ok {
		c.lru.MoveToFront(el)
		idx := el.Value.(*branchItem).idx
		c.mu.Unlock()
		return idx, nil
	}
	if call, ok := c.calls[key]; ok {
		c.mu.Unlock()
		<-call.done
		return call.idx, call.err
	}
	call := &branchCall{done: make(chan struct{})}
	c.calls[key] = call
	c.builds++
	c.mu.Unlock()

	call.idx, call.err = build()

	c.mu.Lock()
	delete(c.calls, key)
	if call.err == nil && call.idx.size() <= c.maxSeqs {
		c.items[key] = c.lru.PushFront(&branchItem{key: key, idx: call.idx})
		c.seqs += call.idx.size()
		for c.seqs > c.maxSeqs || c.lru.Len() > c.maxItems {
			el := c.lru.Back()
			it := el.Value.(*branchItem)
			c.lru.Remove(el)
			delete(c.items, it.key)
			c.seqs -= it.idx.size()
		}
	}
	c.mu.Unlock()
	close(call.done)
	return call.idx, call.err
}
