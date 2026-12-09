package host

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
)

// 预置（计划默认 19、22–24；照 dsh 的 preflight.ts prepareHome）：每次起 agy 进程前建好目录布局，并写好让 agy 无人值守
// 运行所需的文件。agy 自己的字段原样保留，只改我们要定的键。

const (
	// SeedContextWindow 是写进 agy 设置的上下文窗口档位；模型目录里声明的窗口比它小，让 omp 的压缩先于 agy 的触发。
	SeedContextWindow = "512K"
	// seedToolPermission 让 agy 每次调工具都先发 session/request_permission（网关只放行本会话公布的 MCP 工具）。
	seedToolPermission = "request-review"
	// defaultCLIProject 是 agy 给不指名项目的 CLI 会话用的项目 id；文件缺失时 agy 每一步都记一条
	// project_store_get_file_missing。
	defaultCLIProject = "default-cli-project"
)

// prepare 建好 <dir> 下 agy 要用的目录与预置文件，换账号时把它们交给该账号（幂等）。
func (h *Host) prepare(a account) error {
	g := h.GeminiDir()
	dirs := []string{
		h.cfg.Dir, g, h.homeDir(), h.tmpDir(), h.workRoot(), h.logDir(),
		filepath.Join(g, "agy", "conversations"), filepath.Join(g, "agy", "cache"),
		filepath.Join(g, "antigravity", "conversations"),
		filepath.Join(g, "antigravity-cli", "cache"),
		filepath.Join(g, "config", "projects"),
	}
	for _, d := range dirs {
		if err := os.MkdirAll(d, 0o700); err != nil {
			return fmt.Errorf("antigravity: %w", err)
		}
	}
	// 目录可能早先由别的 umask 或旧版本建出；<dir> 与 agy 的几处根目录一律收紧到 0700
	for _, d := range []string{h.cfg.Dir, g, h.workRoot(), h.logDir()} {
		if err := os.Chmod(d, 0o700); err != nil {
			return fmt.Errorf("antigravity: %w", err)
		}
	}
	files := []string{
		filepath.Join(g, "agy", "settings.json"),
		filepath.Join(g, "antigravity-cli", "settings.json"),
		filepath.Join(g, "config", "projects", defaultCLIProject+".json"),
		filepath.Join(g, "agy", "cache", "onboarding.json"),
		filepath.Join(g, "antigravity-cli", "cache", "onboarding.json"),
	}
	err := errors.Join(
		mergeJSON(files[0], seedSettings),
		mergeJSON(files[1], seedSettings),
		mergeJSON(files[2], seedProject),
		mergeJSON(files[3], seedOnboarding),
		mergeJSON(files[4], seedOnboarding),
	)
	if err != nil {
		return err
	}
	return a.own(append(dirs, files...)...)
}

// seedSettings 定下工具权限审查与上下文窗口，其余设置（模型、agy 写的偏好）保留。
func seedSettings(m map[string]any) {
	m["toolPermission"] = seedToolPermission
	m["contextWindow"] = SeedContextWindow
}

// seedProject 写默认 CLI 项目；已有同 id 的记录原样保留（projectResources 归 agy 管）。
func seedProject(m map[string]any) {
	if m["id"] == defaultCLIProject {
		return
	}
	clear(m)
	m["id"] = defaultCLIProject
	m["name"] = "CLI Project"
	m["projectResources"] = map[string]any{}
}

// seedOnboarding 把引导标成已完成，agy 不会停在交互式引导上。
func seedOnboarding(m map[string]any) {
	m["consumerOnboardingComplete"] = true
	m["onboardingComplete"] = true
	if _, ok := m["enterpriseOnboardingComplete"].(bool); !ok {
		m["enterpriseOnboardingComplete"] = false
	}
}

// mergeJSON 读出 path 里的 JSON 对象（缺失或不是对象时从空对象开始），交给 edit 修改，内容变了才写回（0600，先写临时文件再改名）。
func mergeJSON(path string, edit func(map[string]any)) error {
	m := map[string]any{}
	old, err := os.ReadFile(path)
	if err == nil {
		if json.Unmarshal(old, &m) != nil || m == nil {
			m = map[string]any{}
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("antigravity: %w", err)
	}
	// 先解析一份原样的拷贝：agy 写的格式与我们不同，按内容而不是字节比较，没变就不改写
	before := map[string]any{}
	_ = json.Unmarshal(old, &before)
	edit(m)
	if old != nil && reflect.DeepEqual(before, m) {
		return nil
	}
	b, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return fmt.Errorf("antigravity: %w", err)
	}
	return writeFileAtomic(path, append(b, '\n'), 0o600)
}

// writeFileAtomic 把 b 写进 path 同目录的临时文件，再改名覆盖 path。
func writeFileAtomic(path string, b []byte, mode os.FileMode) error {
	f, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".*.tmp")
	if err != nil {
		return fmt.Errorf("antigravity: %w", err)
	}
	ok := false
	defer func() {
		if !ok {
			_ = f.Close()
			_ = os.Remove(f.Name())
		}
	}()
	if _, err := f.Write(b); err != nil {
		return fmt.Errorf("antigravity: %w", err)
	}
	if err := f.Chmod(mode); err != nil {
		return fmt.Errorf("antigravity: %w", err)
	}
	if err := f.Close(); err != nil {
		return fmt.Errorf("antigravity: %w", err)
	}
	if err := os.Rename(f.Name(), path); err != nil {
		return fmt.Errorf("antigravity: %w", err)
	}
	ok = true
	return nil
}
