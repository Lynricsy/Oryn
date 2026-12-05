package ownermem

// versions.go：主题文本的本地版本与固定（M49 方案 4）。主题文本存在 Hindsight 里，orynd 改不了；「撤销文本」的含义是
// 固定一个旧版用于注入，不回滚 Hindsight。刷新前存一版（pre_refresh），读到新哈希时补一版（observed），每主题留 8 版、60 天。
//
// 底线：任何遗忘或失效之后（purgeVersions），清空全部版本的正文，同时清掉固定与注入快照。旧版本可能含刚被遗忘的事实，
// 否则撤销功能就成了泄漏通道。遗忘期间（模型 stale）不存版本；读 Hindsight 与写版本之间若发生了清洗（purgeGen 变了），
// 这次读到的内容一律不存。

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/ids"
	"github.com/Lynricsy/Oryn/internal/memory"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

const (
	// topicVersionMaxAge 是主题版本的保留期（每主题另限 8 版，见 PruneOwnerMemoryTopicVersions）。
	topicVersionMaxAge = 60 * 24 * time.Hour
	versionPreRefresh  = string(apigen.OwnerMemoryTopicVersionPreRefresh)
	versionObserved    = string(apigen.OwnerMemoryTopicVersionObserved)
)

var errVersionPurged = &Error{Status: http.StatusConflict, Code: "version_purged", Message: "这个版本的正文已在遗忘后清空，不能再固定"}

// versionGen 返回当前的清洗代数：在读 Hindsight 之前取，写版本时比对。
func (s *Service) versionGen() uint64 {
	s.verMu.Lock()
	defer s.verMu.Unlock()
	return s.purgeGen
}

func contentHash(c string) string {
	sum := sha256.Sum256([]byte(c))
	return hex.EncodeToString(sum[:])
}

// observeVersions 把读到的主题内容与各主题最新一版比对，哈希变了（或最新一版已清洗）就补存一版。
// gen 是读 Hindsight 之前取的清洗代数；stale 的主题（遗忘后等待刷新）不存。返回 主题 id -> 存下或沿用的版本 id。
func (s *Service) observeVersions(ctx context.Context, gen uint64, contents map[string]string, stale map[string]bool, source string) map[string]string {
	ctx = context.WithoutCancel(ctx)
	s.verMu.Lock()
	defer s.verMu.Unlock()
	if gen != s.purgeGen {
		return nil
	}
	latest, err := s.cfg.Q.ListLatestOwnerMemoryTopicVersions(ctx)
	if err != nil {
		slog.Warn("ownermem: 读主题版本失败", "err", err)
		return nil
	}
	last := make(map[string]db.OwnerMemoryTopicVersion, len(latest))
	for _, v := range latest {
		last[v.ModelID] = v
	}
	topics, err := s.cfg.Q.ListOwnerMemoryTopics(ctx)
	if err != nil {
		return nil
	}
	redact := s.redact(ctx)
	now := s.cfg.Now()
	out := map[string]string{}
	for _, t := range topics {
		c, ok := contents[t.ModelID]
		if !ok || stale[t.ModelID] {
			continue
		}
		c = redact(strings.TrimSpace(c))
		if c == "" {
			continue
		}
		h := contentHash(c)
		if v, ok := last[t.ModelID]; ok && v.ContentHash == h && v.PurgedAt == nil {
			out[t.ModelID] = v.ID
			continue
		}
		id := ids.New("omv")
		if err := s.cfg.Q.InsertOwnerMemoryTopicVersion(ctx, db.InsertOwnerMemoryTopicVersionParams{
			ID: id, ModelID: t.ModelID, Content: &c, ContentHash: h, CapturedAt: now.UnixMilli(), Source: source,
		}); err != nil {
			slog.Warn("ownermem: 存主题版本失败", "topic", t.ModelID, "err", err)
			continue
		}
		out[t.ModelID] = id
		if err := s.cfg.Q.PruneOwnerMemoryTopicVersions(ctx, db.PruneOwnerMemoryTopicVersionsParams{
			ModelID: t.ModelID, Cutoff: now.Add(-topicVersionMaxAge).UnixMilli(),
		}); err != nil {
			slog.Warn("ownermem: 修剪主题版本失败", "topic", t.ModelID, "err", err)
		}
	}
	return out
}

// captureBeforeRefresh 在提交刷新前读一次主题当前文本并存版（哈希与最新一版相同则沿用），返回版本 id；读不到时为空串。
func (s *Service) captureBeforeRefresh(ctx context.Context, b *memory.Bank, id string) string {
	gen := s.versionGen()
	contents, err := s.topicContents(ctx, b)
	if err != nil {
		return ""
	}
	stale, err := b.StaleModelIDs(ctx)
	if err != nil {
		return ""
	}
	return s.observeVersions(ctx, gen, map[string]string{id: contents[id]}, stale, versionPreRefresh)[id]
}

// purgeVersions 是遗忘底线：清空全部主题版本的正文，清掉固定与注入快照。由每个遗忘或失效动作在动作之后调用。
func (s *Service) purgeVersions(ctx context.Context) {
	ctx = context.WithoutCancel(ctx)
	s.verMu.Lock()
	defer s.verMu.Unlock()
	s.purgeGen++
	s.snapGen++ // 生成到一半的记忆段作废，不写回刚删掉的快照（见 Brief）
	now := s.cfg.Now().UnixMilli()
	if err := s.cfg.Q.PurgeOwnerMemoryTopicVersions(ctx, &now); err != nil {
		slog.Error("ownermem: 清空主题版本失败", "err", err)
	}
	if err := s.cfg.Q.ClearOwnerMemoryTopicPins(ctx); err != nil {
		slog.Error("ownermem: 清除主题固定失败", "err", err)
	}
	if err := s.cfg.Q.DeleteOwnerMemorySnapshots(ctx); err != nil {
		slog.Error("ownermem: 清除注入快照失败", "err", err)
	}
}

// pinnedContents 返回被固定且正文还在的主题 id -> 固定版本的正文。
func (s *Service) pinnedContents(ctx context.Context, topics []db.OwnerMemoryTopic) map[string]string {
	out := map[string]string{}
	for _, t := range topics {
		if t.PinnedVersionID == nil {
			continue
		}
		v, err := s.cfg.Q.GetOwnerMemoryTopicVersion(ctx, *t.PinnedVersionID)
		if err != nil || v.ModelID != t.ModelID || v.Content == nil {
			continue
		}
		out[t.ModelID] = *v.Content
	}
	return out
}

// TopicVersions 列出主题的本地版本（新的在前）。
func (s *Service) TopicVersions(ctx context.Context, topicID string) (apigen.OwnerMemoryTopicVersionList, error) {
	t, err := s.cfg.Q.GetOwnerMemoryTopic(ctx, topicID)
	if errors.Is(err, errNoRows) {
		return apigen.OwnerMemoryTopicVersionList{}, errNotFound("主题不存在")
	}
	if err != nil {
		return apigen.OwnerMemoryTopicVersionList{}, err
	}
	rows, err := s.cfg.Q.ListOwnerMemoryTopicVersions(ctx, topicID)
	if err != nil {
		return apigen.OwnerMemoryTopicVersionList{}, err
	}
	out := apigen.OwnerMemoryTopicVersionList{Items: make([]apigen.OwnerMemoryTopicVersion, 0, len(rows)), PinnedVersionID: t.PinnedVersionID}
	for _, v := range rows {
		out.Items = append(out.Items, apigen.OwnerMemoryTopicVersion{
			ID: v.ID, TopicID: v.ModelID, Content: v.Content, CapturedAt: v.CapturedAt,
			Source: apigen.OwnerMemoryTopicVersionSource(v.Source), PurgedAt: v.PurgedAt,
			Pinned: t.PinnedVersionID != nil && *t.PinnedVersionID == v.ID,
		})
	}
	return out, nil
}

// PinTopicVersion 固定一个旧版用于注入（versionID 为 nil 时取消）。只改注入，不回滚 Hindsight；之后有新版时固定仍然生效。
// 固定或取消后清掉注入快照，下一段就用新的内容。
func (s *Service) PinTopicVersion(ctx context.Context, topicID string, versionID *string) error {
	if _, err := s.cfg.Q.GetOwnerMemoryTopic(ctx, topicID); errors.Is(err, errNoRows) {
		return errNotFound("主题不存在")
	} else if err != nil {
		return err
	}
	s.verMu.Lock()
	defer s.verMu.Unlock()
	if versionID != nil {
		v, err := s.cfg.Q.GetOwnerMemoryTopicVersion(ctx, *versionID)
		if errors.Is(err, errNoRows) || (err == nil && v.ModelID != topicID) {
			return errNotFound("这个主题没有这个版本")
		}
		if err != nil {
			return err
		}
		if v.Content == nil || v.PurgedAt != nil {
			return errVersionPurged
		}
	}
	if _, err := s.cfg.Q.SetOwnerMemoryTopicPin(ctx, db.SetOwnerMemoryTopicPinParams{PinnedVersionID: versionID, ModelID: topicID}); err != nil {
		return err
	}
	s.snapGen++
	return s.cfg.Q.DeleteOwnerMemorySnapshots(ctx)
}
