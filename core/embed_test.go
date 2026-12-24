package core

import (
	"regexp"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestPin(t *testing.T) {
	hex64 := regexp.MustCompile(`^[0-9a-f]{64}$`)
	p := Pin()
	for _, k := range []string{"linux-x64", "linux-arm64"} {
		require.Contains(t, p, k)
		assert.Regexp(t, hex64, p[k])
	}
	// 返回副本：改动不影响下一次调用。
	p["linux-x64"] = "x"
	assert.NotEqual(t, "x", Pin()["linux-x64"])
}

func TestSource(t *testing.T) {
	hex64 := regexp.MustCompile(`^[0-9a-f]{64}$`)
	r := Source()
	assert.Regexp(t, `^[^/\s]+/[^/\s]+$`, r.Repo)
	assert.Regexp(t, `^oryn-v`, r.Tag)
	// Runner（M21）按 corePlatform 取键：Apple 芯片 mac 与 Windows x64 上的 Runner（桌面 App 的本机 Agent）
	// 分别需要 darwin-arm64、windows-x64，缺了就启动失败（不出 Intel mac 与 Windows arm64 构建）
	for _, k := range []string{"linux-x64", "linux-arm64", "darwin-arm64", "windows-x64"} {
		require.Contains(t, r.SHA256, k)
		assert.Regexp(t, hex64, r.SHA256[k])
	}
	assert.Equal(t, Pin(), r.SHA256)
	// 返回副本：改动不影响下一次调用。
	r.SHA256["linux-x64"] = "x"
	assert.NotEqual(t, "x", Source().SHA256["linux-x64"])
}

// 升级 Core 后要重新导出 models.yml 的规则，否则控制面会按旧版本判断写法。
func TestModelsSchemaMatchesPin(t *testing.T) {
	if modelsSchema.Tag != src.Tag {
		t.Fatalf("models-schema.json 来自 %s，钉住的 Core 是 %s：运行 scripts/fetch-core.sh 与 scripts/gen-models-schema.sh", modelsSchema.Tag, src.Tag)
	}
}
