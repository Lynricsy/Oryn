//go:build agylive

package live

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// 替身模式（ORYN_AGY_FAKE=1）：agy 的环境由 host 从零构造，替身拿不到 FAKEAGY_SCRIPT，所以写一个包装脚本把 --script 带上。

// writeFakeWrapper 在 <dir>/fake/ 下写替身脚本与包装器，返回包装器路径。
func writeFakeWrapper(dir, fakeagy string) (string, error) {
	fd := filepath.Join(dir, "fake")
	if err := os.MkdirAll(fd, 0o755); err != nil {
		return "", err
	}
	script, err := json.MarshalIndent(fakeScript(), "", "  ")
	if err != nil {
		return "", err
	}
	sp := filepath.Join(fd, "script.json")
	if err := os.WriteFile(sp, script, 0o644); err != nil {
		return "", err
	}
	wrapper := filepath.Join(fd, "agy")
	body := fmt.Sprintf("#!/bin/sh\nexec %q --script %q \"$@\"\n", fakeagy, sp)
	if err := os.WriteFile(wrapper, []byte(body), 0o755); err != nil {
		return "", err
	}
	return wrapper, nil
}

type obj = map[string]any

func toolStep(name string, args obj) obj {
	return obj{"tool": obj{"name": name, "arguments": args, "permission": true}}
}

// fakeScript 是替身的剧本：每个探针的提示词里都带唯一的标记，剧本按标记让替身调相应的工具；其余回合回显 prompt。
func fakeScript() obj {
	turns := []obj{
		{"match": p03ShellMark, "steps": []obj{{"native": obj{"title": "run_command", "kind": "execute", "permission": true}}, {"echo": true}}},
		{"match": p04SingleMark, "steps": []obj{toolStep("probe_echo", obj{"text": "P04-alpha"})}},
		{"match": p04ParallelMark, "steps": []obj{{"tools": []obj{
			{"name": "probe_sleep", "arguments": obj{"seconds": 1, "tag": "A"}},
			{"name": "probe_sleep", "arguments": obj{"seconds": 1, "tag": "B"}},
		}}}},
		{"match": p04HoldMark, "steps": []obj{toolStep("probe_hold", obj{"tag": "H"})}},
		{"match": p04SlowMark, "steps": []obj{{"tool": obj{"name": "probe_slow_header", "arguments": obj{}, "server": "slow"}}}},
		{"match": p04LazyMark, "steps": []obj{{"tools": []obj{
			{"name": "probe_big", "arguments": obj{"x": 1}},
			{"name": "probe_big_lazy", "arguments": obj{"x": 1}},
		}}}},
		{"match": p05ImageMark, "steps": []obj{toolStep("probe_image", obj{})}},
		{"match": p05SteerMark, "steps": []obj{toolStep("probe_steer", obj{})}},
		{"match": p09CallMark, "steps": []obj{toolStep("probe_wait", obj{"tag": "P09"})}},
		{"match": p10Mark, "steps": []obj{{"text": "OK"}, {"genMetadata": obj{"input": 120, "output": 3, "cacheRead": 40, "cacheWrite": 0, "thought": 9}}}},
	}
	for _, n := range p05Sizes {
		turns = append(turns, obj{"match": p05SizeMark(n), "steps": []obj{toolStep("probe_text", obj{"bytes": n})}})
	}
	return obj{"turns": turns}
}

// TestSelfCheckFake 不需要真 agy：现编译 cmd/fakeagy，以替身模式重跑本测试二进制的 P1–P12，确认流程跑得完、报告写得出、
// 不含授权码。用 ORYN_AGY_SELFTEST=1 打开。
func TestSelfCheckFake(t *testing.T) {
	if os.Getenv("ORYN_AGY_SELFTEST") != "1" || os.Getenv("ORYN_AGY_LIVE") != "" {
		t.Skip("设 ORYN_AGY_SELFTEST=1（且不设 ORYN_AGY_LIVE）时运行")
	}
	tmp := t.TempDir()
	fakeagy := filepath.Join(tmp, "fakeagy")
	build := exec.Command("go", "build", "-o", fakeagy, "github.com/Lynricsy/Oryn/cmd/fakeagy")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("编译 fakeagy：%v\n%s", err, out)
	}
	dir := filepath.Join(tmp, "antigravity")
	rep := filepath.Join(tmp, "report.md")
	cmd := exec.Command(os.Args[0], "-test.run", `^TestP(0[1-9]|1[0-2])`, "-test.v", "-test.timeout", "10m")
	var env []string
	for _, kv := range os.Environ() {
		if !strings.HasPrefix(kv, "ORYN_AGY_") {
			env = append(env, kv)
		}
	}
	cmd.Env = append(env, "ORYN_AGY_LIVE=1", "ORYN_AGY_FAKE=1", "ORYN_AGY_PATH="+fakeagy, "ORYN_AGY_DIR="+dir, "ORYN_AGY_REPORT="+rep)
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	start := time.Now()
	err := cmd.Run()
	t.Logf("替身模式跑完 P1–P12，用时 %s", time.Since(start).Round(time.Millisecond))
	if err != nil {
		t.Fatalf("替身模式的探针失败：%v\n%s", err, out.String())
	}
	b, err := os.ReadFile(rep)
	if err != nil {
		t.Fatalf("读报告：%v", err)
	}
	text := string(b)
	for _, id := range []string{"P01", "P02", "P03", "P04", "P05", "P06", "P07", "P08", "P09", "P10", "P11", "P12"} {
		if !strings.Contains(text, "### "+id+" ") {
			t.Errorf("报告里没有 %s 小节", id)
		}
	}
	for _, id := range []string{"P04", "P08", "P11", "P12"} {
		if !strings.Contains(text, "### "+id+" ") || strings.Contains(sectionOf(text, id), "（不通过") {
			t.Errorf("%s 在替身模式下没有通过", id)
		}
	}
	if strings.Contains(text, "❌") {
		t.Errorf("报告里有不成立的流程断言：\n%s", text)
	}
	if strings.Contains(text, fakeCode) {
		t.Errorf("报告里出现了授权码")
	}
	if t.Failed() {
		t.Logf("探针输出：\n%s", out.String())
	}
}

// sectionOf 取报告里某个探针小节的标题行。
func sectionOf(text, id string) string {
	i := strings.Index(text, "### "+id+" ")
	if i < 0 {
		return ""
	}
	end := strings.IndexByte(text[i:], '\n')
	if end < 0 {
		return text[i:]
	}
	return text[i : i+end]
}
