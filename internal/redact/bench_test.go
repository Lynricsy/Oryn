package redact

import (
	"fmt"
	"strings"
	"testing"
)

// 一页公开条目（1 MiB 正文）在 100 个已知密钥下的脱敏开销。
func BenchmarkRawJSON(b *testing.B) {
	vals := make([]Value, 100)
	for i := range vals {
		vals[i] = Value{fmt.Sprint(i), fmt.Sprintf("zq%dTok-7Hf3Kd9LmPq2Xw8Rt5Yn1Xc4", i)}
	}
	r := New(vals)
	raw := []byte(`{"type":"message","message":{"role":"toolResult","content":[{"type":"text","text":"` +
		strings.Repeat(`func (s *Service) Run(ctx context.Context) error { return disk-check(ctx, \"https://example.com/a?b=1\") }\n`, 10000) + `"}]}}`)
	b.SetBytes(int64(len(raw)))
	for b.Loop() {
		r.RawJSON(raw)
	}
}
