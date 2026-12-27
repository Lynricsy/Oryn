package crosscheck

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
)

// 写出去的退回消息要能原样读回意见，且读出来的东西里没有编号、第几轮、给模型的指令与主人补的话。
func TestParseBackRoundTrip(t *testing.T) {
	str := func(s string) *string { return &s }
	num := func(n int) *int { return &n }
	items := []apigen.ThreadCheckItem{
		{Title: "带位置 (见上)", Detail: "第一行\n\n2. 像编号的一行", Path: str("app/(auth)/page.tsx"), Line: num(88)},
		{Title: "没有位置的 (随便说说)", Detail: "一句"},
		{Title: "只有文件", Path: str("README.md")},
	}
	msg := backMessage("chk_1", 2, apigen.ThreadCheckVerdict{Items: items}, "顺便把\n1. 别的也改了")
	id, got, ok := ParseBack(msg)
	require.True(t, ok)
	assert.Equal(t, "chk_1", id)
	assert.Equal(t, items, got)

	for _, s := range []string{"", "帮我看看 [Oryn check chk_1 · round 2 · automatic]\n", "[Oryn check 是什么？", "普通的话"} {
		_, _, ok := ParseBack(s)
		assert.False(t, ok, s)
	}
}
