package ownermem

import (
	"context"
	"fmt"
)

// RerankTexts（仅测试）用给定文本构造候选（id 为 c0、c1……）并重排。
func (s *Service) RerankTexts(ctx context.Context, query string, texts []string) rerankResult {
	cands := make([]hsFact, len(texts))
	for i, t := range texts {
		cands[i] = hsFact{ID: fmt.Sprintf("c%d", i), Text: t}
	}
	return s.rerank(ctx, query, cands)
}

// RerankAt（仅测试）同 RerankTexts，when[i] 是候选 i 的 mentioned_at（空串表示没有）。
func (s *Service) RerankAt(ctx context.Context, query string, texts, when []string) rerankResult {
	cands := make([]hsFact, len(texts))
	for i, t := range texts {
		cands[i] = hsFact{ID: fmt.Sprintf("c%d", i), Text: t}
		if when[i] != "" {
			cands[i].MentionedAt = &when[i]
		}
	}
	return s.rerank(ctx, query, cands)
}

// ForgetWaiting（仅测试）用于在旧实现等副本的门时精确复现复制交错。
func (s *Service) ForgetWaiting(id string) bool {
	s.gatesMu.Lock()
	defer s.gatesMu.Unlock()
	g := s.gates[id]
	return g != nil && g.forgets.Load() != 0
}

// SetAfterDueCheck（仅测试）设置写入通过最后一次资格检查之后的回调。
func (s *Service) SetAfterDueCheck(fn func(threadID string)) { s.afterDueCheck = fn }

// SetBeforeSnapshot（仅测试）设置生成记忆段之后、写快照之前的回调。
func (s *Service) SetBeforeSnapshot(fn func()) { s.beforeSnapshot = fn }

// SetBudgets（仅测试）缩小增量提取的读取 / 重建 / 请求预算，返回恢复函数。
func SetBudgets(read, build, request int) func() {
	r, b, q := readBudget, buildBudget, requestBudget
	readBudget, buildBudget, requestBudget = read, build, request
	return func() { readBudget, buildBudget, requestBudget = r, b, q }
}
