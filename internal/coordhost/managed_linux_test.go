//go:build linux

package coordhost

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"golang.org/x/sys/unix"

	"github.com/Lynricsy/Oryn/core/coretest"
	"github.com/Lynricsy/Oryn/internal/apigen"
)

// 即使 uid/gid 相同，lchown 仍会刷新 ctime，导致以专属账号运行的宿主每次重启都重读模块。
func TestPrepareHomePreservesNativeStamp(t *testing.T) {
	h := t.TempDir()
	path := filepath.Join(h, "module")
	require.NoError(t, os.WriteFile(path, []byte("fixture"), 0600))
	info, err := os.Stat(path)
	require.NoError(t, err)
	before := info.Sys().(*syscall.Stat_t)
	require.NoError(t, prepareHome(h, int(before.Uid), int(before.Gid)))
	after, err := os.Stat(path)
	require.NoError(t, err)
	require.Equal(t, before.Ctim, after.Sys().(*syscall.Stat_t).Ctim)
}

// 小于外置阈值的图片会内联到 JSONL，不能验证图片目录。
func managedImage(t *testing.T) []byte {
	img := image.NewNRGBA(image.Rect(0, 0, 96, 96))
	for i := range img.Pix {
		img.Pix[i] = byte(i*i/257 + i%7)
	}
	var buf bytes.Buffer
	require.NoError(t, png.Encode(&buf, img))
	return buf.Bytes()
}

// 端口模式没有 PID 命名空间帮忙回收后代。确认 daemon 客户端走过连接路径，但没有
// 独立服务继续持库；只强停本测试创建的 orbd，下一次启动必须还能使用同一份数据。
func TestRealOmpCoordinatorHostDeath(t *testing.T) {
	bin := coretest.Omp(t, "../..")
	e := newEnv(t, func(c *Config) { c.OmpPath = bin; c.VerifyOmp = true }, func(h *Host) { h.noNS = true })
	fakeLLM(t, e.f.egress, "completed")
	daemon := filepath.Join(e.h.homeDir(e.orbID), ".omp/run/daemon")
	for i := range 2 {
		succeeded(t, e.runJob("spawn", map[string]any{}), e.h)
		e.hello()
		a, pid := e.startCoordinatorAgent(map[string]string{"models.yml": fakeModels(e.cfg.EgressPort)},
			"Test assistant.\nReply briefly.", []apigen.OmpFrame{{"type": "open_session", "sessionDir": "~/.oryn/threads/" + coordThread, "provider": "fake", "modelId": "fake-model"}})
		a.send(map[string]any{"type": "prompt", "id": "p", "message": "hello"})
		require.Equal(t, "completed", lastAssistantText(a.until("reply", typeIs("agent_end"))))
		require.FileExists(t, filepath.Join(daemon, "token"))
		require.NoFileExists(t, filepath.Join(daemon, "daemon.db"))
		require.NoFileExists(t, filepath.Join(daemon, "daemon.sock"))
		if i == 0 {
			killTestHost(t, e, pid)
		}
	}
}

func killTestHost(t *testing.T, e *testEnv, pid int) {
	t.Helper()
	c := e.child()
	require.NotNil(t, c)
	host, err := unix.PidfdOpen(c.pid, 0)
	require.NoError(t, err)
	defer unix.Close(host)
	agent, err := unix.PidfdOpen(pid, 0)
	require.NoError(t, err)
	defer unix.Close(agent)
	// 禁用本次的自动补位，由用例显式启动下一代。先核对仍是本测试的子进程。
	e.h.mu.Lock()
	current := e.h.children[e.orbID] == c
	if current {
		c.expected = true
	}
	e.h.mu.Unlock()
	require.True(t, current)
	start := time.Now()
	require.NoError(t, unix.PidfdSendSignal(host, unix.SIGKILL, nil, 0))
	select {
	case <-c.done:
	case <-time.After(10 * time.Second):
		t.Fatal("协调宿主没有退出")
	}
	poll := []unix.PollFd{{Fd: int32(agent), Events: unix.POLLIN}}
	for {
		n, err := unix.Poll(poll, 5000)
		if err == unix.EINTR {
			continue
		}
		require.NoError(t, err)
		require.Equal(t, 1, n, "旧 omp 仍在运行")
		break
	}
	t.Logf("强停 orbd 后已确认宿主与 omp 退出：%s", time.Since(start))
}

// 分两次拉起宿主。运行区里有同名文件时仍读受管版本，更新技能后会话能接着使用第一轮的外置图片。
func TestRealOmpManagedHome(t *testing.T) {
	bin := coretest.Omp(t, "../..")
	e := newEnv(t, func(c *Config) { c.OmpPath = bin; c.VerifyOmp = true })
	home := e.h.homeDir(e.orbID)
	state := filepath.Join(home, ".omp/state/omp")
	const skill = "skills/bot-check/SKILL.md"
	skillBody := func(v string) string { return "---\nname: bot-check\ndescription: Check a fixture\n---\n" + v + "\n" }
	var gotImage atomic.Bool
	fakeLLMFunc(t, e.f.egress, func(body []byte) map[string]any {
		if strings.Contains(string(body), "data:image/") {
			gotImage.Store(true)
		}
		return map[string]any{"role": "assistant", "content": "finished"}
	})
	for i := range 2 {
		succeeded(t, e.runJob("spawn", map[string]any{}), e.h)
		e.hello()
		ctl := e.ctl()
		require.NoError(t, ctl.Call(t.Context(), "setup.run", apigen.LinkCtlSetupRunParams{}, nil))
		native := filepath.Join(home, ".oryn/coordinator/natives")
		files, err := filepath.Glob(filepath.Join(native, "*/*/*.node"))
		require.NoError(t, err)
		require.Len(t, files, 1)
		// 由测试进程写入无害文本。即使同名，原生库加载也不应访问这里。
		rel, err := filepath.Rel(native, files[0])
		require.NoError(t, err)
		if i == 0 {
			for name, value := range map[string]string{"models.yml": "providers: {}\n", "config.yml": "tools: {artifactSpillThreshold: 257}\n", "mcp.json": `{"mcpServers":{}}`, skill: skillBody("shadow"), filepath.Join("natives", rel): "not a module"} {
				path := filepath.Join(state, name)
				require.NoError(t, os.MkdirAll(filepath.Dir(path), 0755))
				require.NoError(t, os.WriteFile(path, []byte(value), 0644))
			}
		}
		version := fmt.Sprintf("trusted-%d", i)
		config := map[string]string{"models.yml": strings.Replace(fakeModels(e.cfg.EgressPort), "input: [text]", "input: [text, image]", 1), "config.yml": "tools: {artifactSpillThreshold: 237}\n", "mcp.json": `{"mcpServers":{"managed":{"type":"http","url":"${ORYN_MCP_BASE}/mcp/m0"}}}`, skill: skillBody(version)}
		a, _ := e.startCoordinator(ctl, config, "You are an Oryn assistant.\nDescribe the sample.", []apigen.OmpFrame{{"type": "open_session", "sessionDir": "~/.oryn/threads/" + coordThread, "provider": "fake", "modelId": "fake-model"}}, true, new("mcp-test-token"), nil)
		query := func(kind string, args map[string]any) string {
			t.Helper()
			args["type"] = kind
			args["id"] = kind
			a.send(args)
			f := a.until(kind, responseTo(kind))
			resp := f[len(f)-1]
			require.Equal(t, true, resp["success"], resp)
			return fmt.Sprint(resp["data"])
		}
		require.Contains(t, query("get_settings", map[string]any{"paths": []string{"tools.artifactSpillThreshold"}}), "tools.artifactSpillThreshold:237")
		require.Contains(t, query("oryn_tool_call", map[string]any{"callId": "skill", "toolName": "read", "arguments": map[string]any{"path": "skill://bot-check"}}), version)
		require.Contains(t, query("get_mcp_servers", map[string]any{}), "managed")
		gotImage.Store(false)
		msg := map[string]any{"id": "p", "type": "prompt", "message": "What is in the picture?"}
		if i == 0 {
			msg["images"] = []map[string]string{{"type": "image", "mimeType": "image/png", "data": base64.StdEncoding.EncodeToString(managedImage(t))}}
		}
		a.send(msg)
		frames := a.until("agent_end", typeIs("agent_end"))
		require.Equal(t, "finished", lastAssistantText(frames))
		require.True(t, gotImage.Load())
		succeeded(t, e.runJob("pause", map[string]string{"mode": "stop"}), e.h)
		blobs, err := os.ReadDir(filepath.Join(state, "blobs"))
		require.NoError(t, err)
		require.NotEmpty(t, blobs)
	}
}
