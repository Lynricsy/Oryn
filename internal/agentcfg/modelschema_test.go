package agentcfg

import (
	"encoding/json"
	"fmt"
	"os"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"

	"github.com/Lynricsy/Oryn/core"
)

// 控制面对写法的判断与 Core 一致：用例里的结论由钉住的 Core 自己得出（scripts/gen-models-schema.sh）。
func TestModelsSchemaAgreesWithCore(t *testing.T) {
	raw, err := os.ReadFile("../../core/testdata/models-schema-cases.json")
	require.NoError(t, err)
	var data struct {
		Tag    string
		Junk   []any
		Fields []struct {
			At   []any
			Base map[string]any
			Key  string
			OK   string
		}
		Cases []struct {
			At  []any
			Set map[string]any
			OK  bool
		}
		YAML []struct {
			Text string
			OK   bool
		}
		Skipped []struct {
			Provider map[string]any
			Skipped  bool
		}
	}
	require.NoError(t, json.Unmarshal(raw, &data))
	require.Equal(t, core.Source().Tag, data.Tag, "用例要与钉住的 Core 一起重新生成")

	// 整份配置是否会被 Core 接受：没有 provider 要停用，也没有顶层键要去掉
	accepted := func(text []byte) bool {
		doc, providers, err := parseModels(text)
		require.NoError(t, err, "%s", text)
		require.NoError(t, expandAliases(doc))
		if providers != nil {
			for _, kv := range mapPairs(providers) {
				if checkProvider(kv[1]) != nil {
					return false
				}
			}
		}
		return len(dropBadTopLevel(doc.Content[0])) == 0
	}
	build := func(at []any, set map[string]any) []byte {
		var v any = set
		for i := len(at) - 1; i >= 0; i-- {
			if k, ok := at[i].(string); ok {
				v = map[string]any{k: v}
				continue
			}
			m := map[string]any{"id": "m"}
			for k, x := range v.(map[string]any) {
				m[k] = x
			}
			v = []any{m}
		}
		b, err := json.Marshal(v) // JSON 是 YAML 的子集
		require.NoError(t, err)
		return b
	}
	n := 0
	check := func(text []byte, want bool) {
		n++
		assert.Equal(t, want, accepted(text), "%s", text)
	}
	for _, f := range data.Fields {
		for i, v := range data.Junk {
			set := map[string]any{f.Key: v}
			for k, x := range f.Base {
				if k != f.Key {
					set[k] = x
				}
			}
			check(build(f.At, set), f.OK[i] == '1')
		}
	}
	for _, c := range data.Cases {
		check(build(c.At, c.Set), c.OK)
	}
	for _, c := range data.YAML {
		check([]byte(c.Text), c.OK)
	}
	assert.Greater(t, n, 5000)
	for _, c := range data.Skipped {
		b, err := yaml.Marshal(c.Provider)
		require.NoError(t, err)
		var doc yaml.Node
		require.NoError(t, yaml.Unmarshal(b, &doc))
		assert.Equal(t, c.Skipped, len(skippedNotes("b", doc.Content[0])) > 0, "%s", b)
	}
}

// 别名指回自己或层层翻倍，不能让控制面陷入死循环或占满内存。
func TestExpandAliasesBounded(t *testing.T) {
	bomb := "a0: &a0 [x, x]\n"
	for i := range 40 {
		bomb += fmt.Sprintf("a%d: &a%d [*a%d, *a%d]\n", i+1, i+1, i, i)
	}
	for _, text := range []string{"providers:\n  b: &b\n    headers: *b\n", bomb + "providers: {b: {}}\n"} {
		_, err := Render(map[string][]byte{ModelsFile: []byte(text)}, fakeResolver{})
		assert.ErrorContains(t, err, "别名")
	}
}
