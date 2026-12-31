package threads

import (
	"context"
	"encoding/json"
	"log/slog"
	"sync"

	"github.com/Lynricsy/Oryn/internal/redact"
	"github.com/Lynricsy/Oryn/internal/secrets"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

// 「换人查」的检查环境里有主人的全部环境变量与密钥，而主人能点开看检查的过程：检查对话在进实时缓冲、入库之前就遮掉已知
// 密钥，之后的快照、补发、历史、搜索读到的都是遮过的。普通线程不经这里。

// KnownSecrets 是已知密钥的来源（*secrets.Known 实现）；Rev 不变时集合不变。
type KnownSecrets interface {
	Rev() int64
	Load(ctx context.Context) (*secrets.KnownSet, error)
}

// veil 缓存一份密钥集合对应的遮挡规则。
type veil struct {
	known KnownSecrets

	mu  sync.Mutex
	rev int64
	red *redact.Redactor
}

// SetKnownSecrets 设置检查对话要遮的密钥（Serve 前调用）；不设置时只按凭据格式遮。
func (s *Service) SetKnownSecrets(k KnownSecrets) { s.veil.known = k }

func (v *veil) load(ctx context.Context) (*redact.Redactor, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.known == nil {
		if v.red == nil {
			v.red = redact.New(nil)
		}
		return v.red, nil
	}
	if v.red != nil && v.rev == v.known.Rev() {
		return v.red, nil
	}
	set, err := v.known.Load(ctx)
	if err != nil {
		return nil, err
	}
	v.rev, v.red = set.Rev, set.Redactor.With("secret", nil)
	return v.red, nil
}

// isCheck 报告线程跑在检查环境里（orbs.check_only）。
func (s *Service) isCheck(ctx context.Context, row db.Thread) (bool, error) {
	if row.Hidden != 1 || row.OrbID == nil {
		return false, nil
	}
	orb, err := s.st.Q.GetOrb(ctx, *row.OrbID)
	return orb.CheckOnly, err
}

// veilFrame 返回检查对话的帧可以给人看的形态；ok=false 表示这一帧不显示。读不到密钥时只留回合起止的类型，内容一律不放。
func (s *Service) veilFrame(ctx context.Context, t *thread, typ string, frame json.RawMessage) (json.RawMessage, bool) {
	if !t.drainingCheck.Load() {
		red, err := s.veil.load(ctx)
		if err == nil {
			return t.veiled.Mask(red, frame)
		}
		slog.Warn("threads: 读不到已知密钥，检查过程先不显示", "thread", t.id, "err", err)
	}
	switch typ {
	case "agent_start", "agent_end", "session_settled":
		return json.RawMessage(`{"type":"` + typ + `"}`), true
	}
	return nil, false
}

// veilLines 遮掉检查对话的会话行；出错时这批不入库，orbd 稍后重发。
func (s *Service) veilLines(ctx context.Context, lines []string) ([]string, error) {
	red, err := s.veil.load(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]string, len(lines))
	for i, l := range lines {
		out[i] = string(red.Raw(json.RawMessage(l)))
	}
	return out, nil
}
