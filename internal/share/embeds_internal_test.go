package share

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/Lynricsy/Oryn/internal/apigen"
)

// 实时推送（WSHandler 的 Filter）与分页共用 publicEmbeds：只留下清洗后的公开内容里仍写着的目标。
func TestPublicEmbedsKeepsOnlyVisibleTargets(t *testing.T) {
	es := []apigen.EntryEmbed{{Target: "a.png"}, {Target: "b.mp4"}, {Target: "c.png"}}
	payload := []byte(`{"type":"message","message":{"role":"assistant","content":[{"type":"text","text":"![a](a.png) ` + "`![c](c.png)`" + ` ![b](b.mp4)"}]}}`)
	assert.Equal(t, []apigen.EntryEmbed{{Target: "a.png"}, {Target: "b.mp4"}}, publicEmbeds(payload, es))
	assert.Nil(t, publicEmbeds([]byte(`{"type":"message"}`), es), "隐藏条目的空壳不带快照")
	assert.Nil(t, publicEmbeds(payload, nil))
}
