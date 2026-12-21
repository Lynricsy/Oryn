package threads

import (
	"sync"
	"time"
)

// Presence 按私有 WS 连接保存焦点与短时活跃信号。零值可用，不持线程锁。
type Presence struct {
	mu    sync.Mutex
	conns map[string]viewer
	// Changed 在服务启动前注册。解锁后只通知哪个线程需要重查，不传可能过时的状态。
	Changed func(threadID string)
}

type viewer struct {
	threadID, surface string // surface 为空表示尚未上报，兼容旧客户端
	active            bool
	lastActiveAt      time.Time
}

// Focus 只切换正在看的线程，取消焦点仍保留连接的活跃信号。
func (p *Presence) Focus(connID, threadID string) {
	p.update(connID, func(v *viewer) { v.threadID = threadID })
}

// Report 记录服务端收到的在场信号，不改变焦点。
func (p *Presence) Report(connID string, active bool, surface string, now time.Time) {
	p.update(connID, func(v *viewer) {
		v.surface, v.active = surface, active
		if active {
			v.lastActiveAt = now
		}
	})
}

// Drop 在连接断开时移除焦点和在场信号。
func (p *Presence) Drop(connID string) {
	p.update(connID, func(v *viewer) { *v = viewer{} })
}

func (p *Presence) update(connID string, change func(*viewer)) {
	p.mu.Lock()
	v := p.conns[connID]
	prev := v.threadID
	change(&v)
	if v == (viewer{}) {
		delete(p.conns, connID)
	} else {
		if p.conns == nil {
			p.conns = make(map[string]viewer)
		}
		p.conns[connID] = v
	}
	p.mu.Unlock()
	if p.Changed != nil {
		if prev != "" && prev != v.threadID {
			p.Changed(prev)
		}
		if v.threadID != "" {
			p.Changed(v.threadID)
		}
	}
}

// MostRecentActive 返回最近仍活跃的连接 ID，无匹配时返回空串。不要求聚焦线程，
// 也不把仅上报焦点的旧客户端视为可接收操作的设备；同一时刻按连接 ID 取最小值。
func (p *Presence) MostRecentActive(now time.Time, idle time.Duration) string {
	p.mu.Lock()
	defer p.mu.Unlock()
	cutoff := now.Add(-idle)
	var id string
	var latest time.Time
	for connID, v := range p.conns {
		if !v.active || v.surface == "" || !v.lastActiveAt.After(cutoff) {
			continue
		}
		if id == "" || v.lastActiveAt.After(latest) || (v.lastActiveAt.Equal(latest) && connID < id) {
			id, latest = connID, v.lastActiveAt
		}
	}
	return id
}

// Watch 是同一线程所有观看者的合并结果。Until 为下一次需要复查的时间，零值表示无需按时间复查。
type Watch struct {
	Active, MobileOnly bool
	Until              time.Time
}

// Watch 判断是否有人正在看线程。只要电脑仍在看就不适用手机宽限；旧连接只认焦点。
func (p *Presence) Watch(threadID string, now time.Time, idle time.Duration) Watch {
	if p == nil || threadID == "" {
		return Watch{}
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	var w Watch
	for _, v := range p.conns {
		if v.threadID != threadID {
			continue
		}
		if v.surface == "" {
			return Watch{Active: true}
		}
		until := v.lastActiveAt.Add(idle)
		if !v.active || !now.Before(until) {
			continue
		}
		mobile := v.surface == "mobile"
		if !w.Active || (w.MobileOnly && !mobile) || (w.MobileOnly == mobile && until.After(w.Until)) {
			w = Watch{Active: true, MobileOnly: mobile, Until: until}
		}
	}
	return w
}
