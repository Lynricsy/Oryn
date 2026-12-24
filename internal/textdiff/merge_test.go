package textdiff

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestMerge3(t *testing.T) {
	for name, c := range map[string]struct {
		base, cur, mine string
		// 全部取 mine 时的结果，与要选的处数、其中两边都改过的处数
		want               string
		changes, conflicts int
	}{
		"只有 mine 改过":      {"a b c", "a b c", "a x c", "a x c", 1, 0},
		"改在不同的地方":         {"a b c d e", "A b c d e", "a b c d E", "A b c d E", 1, 0},
		"改了同一行":           {"a b c", "a x c", "a y c", "a y c", 1, 1},
		"两边改得一样":          {"a b c", "a x c", "a x c", "a x c", 0, 0},
		"mine 删行、cur 没动":  {"a b c", "a b c", "a c", "a c", 1, 0},
		"mine 删掉 cur 改过的": {"a b c", "a x c", "a c", "a c", 1, 1},
		"两边都在末尾添加":        {"a", "a x", "a y", "a y", 1, 1},
		"没有共同祖先":          {"", "", "a b", "a b", 1, 0},
		"mine 没改":         {"a b", "a c", "a b", "a c", 0, 0},
		"一处跨过另一边的两处":      {"a b c d", "A b C d", "x d", "x d", 1, 1},
	} {
		t.Run(name, func(t *testing.T) {
			var cur, mine []string
			changes, conflicts := 0, 0
			for _, p := range Merge3(strings.Fields(c.base), strings.Fields(c.cur), strings.Fields(c.mine)) {
				cur = append(cur, p.Cur...)
				if !p.Change {
					mine = append(mine, p.Cur...)
					continue
				}
				mine = append(mine, p.Mine...)
				changes++
				if p.Conflict {
					conflicts++
				}
			}
			assert.Equal(t, c.cur, strings.Join(cur, " "), "一处都不选时等于 cur")
			assert.Equal(t, c.want, strings.Join(mine, " "))
			assert.Equal(t, [2]int{c.changes, c.conflicts}, [2]int{changes, conflicts})
		})
	}
}
