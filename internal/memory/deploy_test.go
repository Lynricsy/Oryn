package memory_test

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/memory"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

// 「我已重启」一次把各用途的协议类型与重排模式都记为已部署，所以 LLM 协议（旧版 `.env` 按模型协议写的用途）与重排模式
// 同时待部署时，模型卡与接口卡给出的片段都必须覆盖两部分：只按其中一张卡改 `.env` 就确认，会误清另一部分的提醒。
func TestMemoryDeploySnippetCoversAllPending(t *testing.T) {
	ctx := context.Background()
	e := newAdmEnv(t, nil)
	e.configure(t, "http://127.0.0.1:1") // .env 已生成：各用途 openai、重排 rrf
	catalog := []memory.CatalogModel{{ProviderKey: "openai", ModelID: "gpt-x", Name: "GPT X"}}
	legacy := func(rerank string) {
		t.Helper()
		_, err := e.st.Q.SetMemoryDeployedFamilies(ctx, db.SetMemoryDeployedFamiliesParams{
			DeployedFamilies: `{"default":"openai","reflect":"anthropic","rerank":"` + rerank + `"}`, UpdatedAt: 2,
		})
		require.NoError(t, err)
	}
	const reflectLine = "HINDSIGHT_API_REFLECT_LLM_PROVIDER=openai\n"
	const rerankLine = "HINDSIGHT_API_RERANKER_PROVIDER=cohere\n"

	// 只有重排待部署：接口卡只给重排行，模型卡没有提醒
	_, err := e.svc.PutEndpoint(ctx, apigen.MemoryEndpointRerank, apigen.MemoryEndpointUpdate{
		BaseURL: "https://rerank.example.com", Model: "bge-reranker", APIKey: new("sk-rerank"),
	})
	require.NoError(t, err)
	eps, err := e.svc.Endpoints(ctx)
	require.NoError(t, err)
	require.True(t, eps.NeedsRestart)
	assert.Contains(t, *eps.EnvSnippet, rerankLine)
	assert.NotContains(t, *eps.EnvSnippet, "_LLM_")
	m, err := e.svc.Models(ctx, catalog)
	require.NoError(t, err)
	assert.Nil(t, m.EnvSnippet)

	// 旧版部署里 reflect 写的 anthropic：两张卡的片段都同时带 reflect 与重排的行
	legacy("rrf")
	m, err = e.svc.Models(ctx, catalog)
	require.NoError(t, err)
	require.NotNil(t, m.EnvSnippet)
	assert.Contains(t, *m.EnvSnippet, reflectLine)
	assert.Contains(t, *m.EnvSnippet, rerankLine, "模型卡的片段要带上待部署的重排")
	eps, err = e.svc.Endpoints(ctx)
	require.NoError(t, err)
	require.NotNil(t, eps.EnvSnippet)
	assert.Equal(t, *m.EnvSnippet, *eps.EnvSnippet, "两张卡给出同一份完整片段")
	assert.NotContains(t, *eps.EnvSnippet, "sk-rerank")

	// 确认后两边都清除
	m, err = e.svc.ConfirmDeployed(ctx, catalog)
	require.NoError(t, err)
	assert.Nil(t, m.EnvSnippet)
	eps, err = e.svc.Endpoints(ctx)
	require.NoError(t, err)
	assert.False(t, eps.NeedsRestart)
	assert.Nil(t, eps.EnvSnippet)

	// 只有 LLM 协议待部署：接口卡不提醒，模型卡只给 LLM 行
	legacy("cohere")
	m, err = e.svc.Models(ctx, catalog)
	require.NoError(t, err)
	require.NotNil(t, m.EnvSnippet)
	assert.Contains(t, *m.EnvSnippet, reflectLine)
	assert.NotContains(t, *m.EnvSnippet, "RERANKER")
	eps, err = e.svc.Endpoints(ctx)
	require.NoError(t, err)
	assert.False(t, eps.NeedsRestart)
}

// 部署检查脚本：Oryn 生成的 `.env` 通过；改成直连、漏写地址、用了不认识的设置、读不到配置时都给出结论并以非零退出，不打印密钥。
func TestCheckRelayScript(t *testing.T) {
	e := newAdmEnv(t, nil)
	e.configure(t, "http://127.0.0.1:1")
	out, err := e.svc.GenerateEnvFile(context.Background())
	require.NoError(t, err)
	run := func(env string) (string, error) {
		cmd := exec.Command("bash", "../../deploy/hindsight/check-relay.sh", "-")
		cmd.Stdin = strings.NewReader(env)
		b, err := cmd.CombinedOutput()
		assert.NotContains(t, string(b), "omr_")
		return string(b), err
	}
	got, err := run(strings.ReplaceAll(out.Content, "://", "://someone:hunter2@"))
	require.NoError(t, err, got)
	assert.Contains(t, got, "HINDSIGHT_API_LLM_BASE_URL → "+strings.TrimPrefix(testPublicURL, "https://"), "给出主机名供核对")
	assert.NotContains(t, got, "hunter2")
	drop := regexp.MustCompile(`(?m)^HINDSIGHT_API_LLM_BASE_URL=.*\n`).ReplaceAllString(out.Content, "")
	embed := regexp.MustCompile(`(?m)^HINDSIGHT_API_EMBEDDINGS_OPENAI_BASE_URL=.*$`).ReplaceAllString(out.Content, "HINDSIGHT_API_EMBEDDINGS_OPENAI_BASE_URL=https://api.example.com/v1")
	for name, c := range map[string][2]string{
		"漏写地址":     {drop, "直连"},
		"嵌入直连":     {embed, "直连"},
		"单项换了供应商":  {out.Content + "\nHINDSIGHT_API_RERANKER_PROVIDER=siliconflow\n", "直连"},
		"不认识的供应商项": {out.Content + "\nHINDSIGHT_API_VLM_PROVIDER=openai\n", "无法确认"},
		"末尾没有换行":   {strings.TrimRight(out.Content, "\n") + "\nHINDSIGHT_API_EMBEDDINGS_OPENAI_BASE_URL=https://api.example.com/v1", "直连"},
		"读不到":      {"", "无法确认"},
	} {
		got, err := run(c[0])
		assert.Error(t, err, name)
		assert.Contains(t, got, c[1], name)
	}
}

// 默认用法查 compose 配置与已有容器：Docker 连不上时 config 照样成功，不能当成「没有容器」。
func TestCheckRelayScriptDocker(t *testing.T) {
	if _, err := exec.LookPath("jq"); err != nil {
		t.Skip("没有 jq")
	}
	const relay, direct = "https://oryn.test/memory-relay/v1/default", "https://api.example.com/v1"
	for name, c := range map[string]struct{ ps, url, want string }{
		"没有容器":  {"true", relay, ""},
		"容器经中转": {"echo c1", relay, ""},
		"容器直连":  {"echo c1", direct, "直连"},
		"连不上":   {"exit 1", relay, "无法确认"},
	} {
		dir := t.TempDir()
		fake := "#!/bin/sh\ncase \"$*\" in\n*config*) echo '{\"services\":{\"api\":{\"environment\":{\"HINDSIGHT_API_LLM_BASE_URL\":\"" + relay + "\"}}}}' ;;\n" +
			"*ps*) " + c.ps + " ;;\ninspect*) echo '[{\"Config\":{\"Env\":[\"HINDSIGHT_API_LLM_BASE_URL=" + c.url + "\"]}}]' ;;\nesac\n"
		require.NoError(t, os.WriteFile(filepath.Join(dir, "docker"), []byte(fake), 0o755))
		cmd := exec.Command("bash", "../../deploy/hindsight/check-relay.sh")
		cmd.Env = append(os.Environ(), "PATH="+dir+":"+os.Getenv("PATH"))
		b, err := cmd.CombinedOutput()
		if c.want == "" {
			assert.NoError(t, err, "%s：%s", name, b)
			continue
		}
		assert.Error(t, err, name)
		assert.Contains(t, string(b), c.want, name)
	}
}
