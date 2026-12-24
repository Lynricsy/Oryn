package textdiff

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
)

// 统一 diff：只有改动附近的上下文进分段，相隔远的改动分成两段；行号按旧 / 新文件计。
func TestUnifiedHunks(t *testing.T) {
	var a, b []string
	for i := range 20 {
		line := string(rune('a' + i))
		a = append(a, line)
		b = append(b, line)
	}
	b[1] = "B"
	b = append(b[:15], append([]string{"new"}, b[15:]...)...)
	assert.Equal(t, "@@ -1,5 +1,5 @@\n a\n-b\n+B\n c\n d\n e\n@@ -13,6 +13,7 @@\n m\n n\n o\n+new\n p\n q\n r\n", Unified(strings.Join(a, "\n"), strings.Join(b, "\n")))
	assert.Empty(t, Unified("a\n", "a"))
	assert.Equal(t, "@@ -0,0 +1,2 @@\n+x\n+y\n", Unified("", "x\ny\n"))
}
