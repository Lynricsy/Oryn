package host

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/envtest"
)

func readJSONFile(t *testing.T, path string) map[string]any {
	t.Helper()
	b, err := os.ReadFile(path)
	require.NoError(t, err)
	var m map[string]any
	require.NoError(t, json.Unmarshal(b, &m))
	return m
}

// 预置：定下工具权限审查与上下文窗口，agy 自己写的其它字段保留；已有同 id 的默认项目原样保留，引导标成已完成；
// 目录收紧到 0700；重复执行不改写没变的文件。
func TestPrepareSeedsAndPreserves(t *testing.T) {
	h := testHost(t, "", Options{})
	g := h.GeminiDir()
	settings := filepath.Join(g, "agy", "settings.json")
	project := filepath.Join(g, "config", "projects", "default-cli-project.json")
	onboarding := filepath.Join(g, "agy", "cache", "onboarding.json")
	require.NoError(t, os.MkdirAll(filepath.Dir(settings), 0o755))
	require.NoError(t, os.MkdirAll(filepath.Dir(project), 0o755))
	require.NoError(t, os.WriteFile(settings, []byte(`{"model":"Gemini 4 Carbon (High)","toolPermission":"always-allow","contextWindow":"1M"}`), 0o600))
	require.NoError(t, os.WriteFile(project, []byte(`{"id":"default-cli-project","name":"Mine","projectResources":{"x":1}}`), 0o600))

	require.NoError(t, h.prepare(sameUser))
	assert.Equal(t, map[string]any{"model": "Gemini 4 Carbon (High)", "toolPermission": "request-review", "contextWindow": "512K"},
		readJSONFile(t, settings))
	assert.Equal(t, map[string]any{"toolPermission": "request-review", "contextWindow": "512K"},
		readJSONFile(t, filepath.Join(g, "antigravity-cli", "settings.json")))
	assert.Equal(t, "Mine", readJSONFile(t, project)["name"], "已有的默认项目归 agy 管，不覆盖")
	assert.Equal(t, map[string]any{"consumerOnboardingComplete": true, "onboardingComplete": true, "enterpriseOnboardingComplete": false},
		readJSONFile(t, onboarding))
	for _, d := range []string{h.Dir(), g, h.workRoot(), h.logDir(), h.homeDir(), h.tmpDir(), filepath.Join(g, "agy", "conversations")} {
		st, err := os.Stat(d)
		require.NoError(t, err)
		assert.True(t, st.IsDir())
		if d != filepath.Join(g, "agy", "conversations") {
			assert.Equal(t, os.FileMode(0o700), st.Mode().Perm(), d)
		}
	}

	require.NoError(t, os.WriteFile(project, []byte(`{"id":"other"}`), 0o600))
	before, err := os.Stat(settings)
	require.NoError(t, err)
	require.NoError(t, h.prepare(sameUser))
	assert.Equal(t, "default-cli-project", readJSONFile(t, project)["id"], "id 不对的项目记录被重写")
	after, err := os.Stat(settings)
	require.NoError(t, err)
	assert.Equal(t, before.ModTime(), after.ModTime(), "内容没变的文件不改写")
}

// WorkDir：键只接受安全字符；每次返回 0700 的空目录（上一次留下的内容清掉）。SignOut 删掉凭据目录与全部工作目录。
func TestWorkDirAndSignOut(t *testing.T) {
	h := testHost(t, "", Options{})
	for _, bad := range []string{"", "../x", "a/b", ".", strings.Repeat("a", 129)} {
		_, err := h.WorkDir(bad)
		assert.Error(t, err, bad)
	}
	dir, err := h.WorkDir("abc123")
	require.NoError(t, err)
	assert.Equal(t, filepath.Join(h.Dir(), "work", "abc123"), dir)
	require.NoError(t, os.WriteFile(filepath.Join(dir, "leftover"), []byte("x"), 0o600))
	dir, err = h.WorkDir("abc123")
	require.NoError(t, err)
	ents, err := os.ReadDir(dir)
	require.NoError(t, err)
	assert.Empty(t, ents, "工作目录是空的")
	st, err := os.Stat(dir)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o700), st.Mode().Perm())

	cred := filepath.Join(h.GeminiDir(), "agy", "antigravity-oauth-token")
	require.NoError(t, os.WriteFile(cred, []byte("token"), 0o600))
	require.NoError(t, h.SignOut())
	for _, p := range []string{h.GeminiDir(), h.workRoot()} {
		_, err := os.Stat(p)
		assert.ErrorIs(t, err, os.ErrNotExist, p)
	}
	_, err = os.Stat(h.Dir())
	assert.NoError(t, err, "antigravity 目录本身保留（bin、账本）")
}

func TestAutoUserName(t *testing.T) {
	a := AutoUserName("/var/lib/oryn/antigravity")
	assert.Regexp(t, regexp.MustCompile(`^oryn-agy-[0-9a-f]{8}$`), a)
	assert.Equal(t, a, AutoUserName("/var/lib/oryn/antigravity/"), "按绝对路径取摘要")
	assert.NotEqual(t, a, AutoUserName("/srv/oryn/antigravity"))
	assert.LessOrEqual(t, len(a), 32, "useradd 的账号名长度上限")
}

// 环境从零构造：只有出口代理一个出口、凭据落文件的三个开关、关自动更新；不带 orynd 自己的环境。
func TestEnv(t *testing.T) {
	t.Setenv("ORYN_SECRET_FOR_TEST", "x")
	h := testHost(t, "", Options{})
	env := envtest.Parse(h.env())
	proxy := "http://" + h.Proxy().Addr()
	for k, want := range map[string]string{
		"PATH": "/usr/bin:/bin", "LANG": "C.UTF-8", "HOME": filepath.Join(h.GeminiDir(), "home"),
		"HTTPS_PROXY": proxy, "HTTP_PROXY": proxy, "NO_PROXY": "127.0.0.1", "AGY_CLI_DISABLE_AUTO_UPDATE": "1",
		"SSH_TTY": "oryn", "AGY_ACP_FORCE_FILE_STORAGE": "1", "DBUS_SESSION_BUS_ADDRESS": "unix:path=/nonexistent",
	} {
		envtest.Equal(t, env, k, want)
	}
	envtest.NoneContain(t, env, "ORYN_SECRET_FOR_TEST")
}

// ExecArgs 往返解析；各种缺参、root uid、相对路径都被拒。
func TestParseExecArgs(t *testing.T) {
	a := ExecArgs{UID: 1001, GID: 1002, Port: 4321, ReadWrite: []string{"/d/gemini", "/d/work"}, ReadOnly: []string{"/etc/ssl"},
		Exec: []string{"/d/bin/1.5.22"}, Argv: []string{"/d/bin/1.5.22/agy", "acp", "--rw", "x"}}
	args := a.Args()
	assert.Equal(t, ExecCommand, args[0])
	got, err := ParseExecArgs(args[1:])
	require.NoError(t, err)
	assert.Equal(t, a, got, "-- 之后的参数原样保留，即使长得像 flag")

	same := ExecArgs{UID: -1, GID: -1, Port: 1, Argv: []string{"/bin/agy"}}
	got, err = ParseExecArgs(same.Args()[1:])
	require.NoError(t, err)
	assert.Equal(t, -1, got.UID)

	for name, args := range map[string][]string{
		"root":     {"--uid", "0", "--gid", "0", "--port", "1", "--", "/bin/agy"},
		"no-uid":   {"--gid", "1", "--port", "1", "--", "/bin/agy"},
		"gid":      {"--uid", "5", "--port", "1", "--", "/bin/agy"},
		"port":     {"--uid", "5", "--gid", "5", "--", "/bin/agy"},
		"rel-bin":  {"--uid", "5", "--gid", "5", "--port", "1", "--", "agy"},
		"rel-path": {"--uid", "5", "--gid", "5", "--port", "1", "--rw", "work", "--", "/bin/agy"},
		"no-dash":  {"--uid", "5", "--gid", "5", "--port", "1", "/bin/agy"},
	} {
		_, err := ParseExecArgs(args)
		assert.Error(t, err, name)
	}
}
