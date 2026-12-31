//go:build linux

package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime/debug"
	"slices"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

// 入口、机器和产物均由外部审批的计划绑定。没有演练模式或可执行字符串。
type upgradePlan struct {
	Commit, EngineSHA256                       string
	Start, CloseBefore, StopBefore             time.Time
	BudgetSeconds, QuietSeconds, HealthSeconds int
	Gate                                       gatePolicy
	Cold                                       config
	MinBackupBytes                             int64
	RunDir, OldVersion, NewVersion             string
	NewSchema                                  int
	Ports                                      []int
	HealthPort, RescuePort                     int
	ControlUnit                                string
	ProviderUnits                              []string
	MemoryContainer                            string
	OldImage, NewImage                         string
	DiskList, DiskListSHA256                   string
	Files                                      []exchange
}

// Next 必须在 Live 的同一文件系统，且由管理员预置、核准权限和属主。
type exchange struct {
	Live, Next, OldSHA256, NewSHA256 string
}

func hashFile(path string) (string, error) {
	f, err := openDisk(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() {
		return "", errors.New("需要普通文件")
	}
	h := sha256.New()
	if _, err = io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func validSHA(s string) bool { _, err := hex.DecodeString(s); return err == nil && len(s) == 64 }

func (p *upgradePlan) validate() error {
	if !validSHA(p.EngineSHA256) || len(p.Commit) != 40 || !validSHA(p.DiskListSHA256) {
		return errors.New("缺少完整的提交号或批准摘要")
	}
	if p.Start.IsZero() || !p.Start.Before(p.CloseBefore) || p.CloseBefore.After(p.StopBefore) || p.StopBefore.Sub(p.Start) > time.Hour {
		return errors.New("窗口无效")
	}
	if p.BudgetSeconds < 1 || p.BudgetSeconds > 3600 || p.HealthSeconds < 1 || p.HealthSeconds > 300 || p.QuietSeconds < 10 || p.QuietSeconds > 300 || p.Gate.ScheduleGuardSeconds < int64(p.BudgetSeconds) {
		return errors.New("不合法的停机、空闲、定时保护或健康检查预算")
	}
	if p.NewSchema < p.Cold.Schema || p.OldVersion == "" || p.NewVersion == "" || p.NewVersion == p.OldVersion || len(p.Files) == 0 {
		return errors.New("缺少新旧版本、库号或切换文件")
	}
	if err := p.Cold.validate(); err != nil {
		return err
	}
	if p.MinBackupBytes < 1 {
		return errors.New("缺少预估备份容量")
	}
	if p.Cold.Root != nil {
		return errors.New("根盘必须由三盘预验提供，不从计划直接指定")
	}
	if len(p.ProviderUnits) == 0 || !slices.Equal(p.Cold.Units, append([]string{p.ControlUnit}, p.ProviderUnits...)) {
		return errors.New("冷备写入者必须与控制面、供应端一致")
	}
	for _, unit := range append(slices.Clone(p.Cold.Units), p.Cold.UpgradeUnit) {
		if !regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_@.-]*\.service$`).MatchString(unit) {
			return errors.New("不合法的服务单元")
		}
	}
	if !regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]*$`).MatchString(p.MemoryContainer) {
		return errors.New("必须指定记忆 API 容器")
	}
	if !strings.HasPrefix(p.OldImage, "sha256:") || !strings.HasPrefix(p.NewImage, "sha256:") || !validSHA(strings.TrimPrefix(p.OldImage, "sha256:")) || !validSHA(strings.TrimPrefix(p.NewImage, "sha256:")) || p.NewImage == p.OldImage {
		return errors.New("必须分别指定两个已加载的镜像 ID")
	}
	if p.RescuePort <= 0 || p.RescuePort > 65535 {
		return errors.New("须明确独立救援端口")
	}
	for _, port := range p.Ports {
		if port <= 0 || port > 65535 || port == 22 || port == p.RescuePort {
			return errors.New("业务端口无效或与救援端口重叠")
		}
	}
	if !slices.Contains(p.Ports, p.HealthPort) {
		return errors.New("业务端口必须含健康检查端口")
	}
	seen := map[string]bool{}
	for _, f := range p.Files {
		if !validSHA(f.OldSHA256) || !validSHA(f.NewSHA256) || !slices.Contains(p.Cold.Files, f.Live) {
			return errors.New("替换目标必须纳入冷备，且绑定两个摘要")
		}
		for _, path := range []string{f.Live, f.Next} {
			if seen[path] {
				return errors.New("重复的切换路径")
			}
			seen[path] = true
		}
		for _, path := range p.Cold.paths() {
			if f.Next == path || strings.HasPrefix(f.Next, path+"/") {
				return errors.New("暂存文件不可混入冷备")
			}
		}
	}
	for _, path := range []string{p.RunDir, p.Cold.Backup} {
		if filepath.Clean(path) != path || !filepath.IsAbs(path) {
			return errors.New("工作和备份位置必须是绝对路径")
		}
		if err := canonical(filepath.Dir(path)); err != nil {
			return err
		}
		for _, root := range p.Cold.paths() {
			if path == root || strings.HasPrefix(path, root+"/") {
				return errors.New("工作或备份位置与数据重叠")
			}
		}
		if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("位置已用或不可访问：%s", path)
		}
	}
	if p.RunDir == p.Cold.Backup {
		return errors.New("工作目录和备份目录不能相同")
	}
	// 防止误把两份模板指向同一个单元或把未验证的输入当作新旧两个版本。
	units := map[string]bool{p.Cold.UpgradeUnit: true}
	for _, unit := range p.Cold.Units {
		if units[unit] {
			return errors.New("单元重复")
		}
		units[unit] = true
	}
	return nil
}

func (p *upgradePlan) verifyEngine() error {
	info, ok := debug.ReadBuildInfo()
	if !ok {
		return errors.New("无编译信息")
	}
	rev, clean := "", false
	for _, s := range info.Settings {
		switch s.Key {
		case "vcs.revision":
			rev = s.Value
		case "vcs.modified":
			clean = s.Value == "false"
		}
	}
	if !clean || rev != p.Commit {
		return errors.New("升级器不是批准的干净提交")
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	h, err := hashFile(exe)
	if err != nil {
		return err
	}
	if h != p.EngineSHA256 {
		return errors.New("升级器摘要不匹配")
	}
	return nil
}

func (p *upgradePlan) window(now time.Time, closing bool) error {
	end := p.StopBefore
	if closing {
		end = p.CloseBefore
	}
	if now.Before(p.Start) || !now.Before(end) {
		return errors.New("不在批准的窗口内")
	}
	return nil
}

func tool(timeout time.Duration, input, name string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Stdin = strings.NewReader(input)
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("%s 操作失败：%w", name, err)
	}
	return strings.TrimSpace(string(out)), nil
}

func (p *upgradePlan) health(version string) error {
	transport := &http.Transport{DialContext: (&net.Dialer{LocalAddr: &net.TCPAddr{IP: net.IPv4(127, 0, 0, 2)}}).DialContext, DisableKeepAlives: true}
	client := http.Client{Transport: transport, Timeout: 2 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	base := "http://127.0.0.1:" + strconv.Itoa(p.HealthPort)
	for _, path := range []string{"/healthz", "/api/v1/threads"} {
		r, err := client.Get(base + path)
		if err != nil {
			return err
		}
		defer r.Body.Close()
		if path == "/healthz" {
			var status struct {
				OK      bool
				Version string
			}
			if r.StatusCode != 200 || json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&status) != nil || !status.OK || status.Version != version {
				return errors.New("健康检查或版本不匹配")
			}
		} else if r.StatusCode != http.StatusUnauthorized {
			return errors.New("未认证的会话请求未被拒绝")
		}
	}
	return nil
}

func liveSchema(data string, expected int) error {
	u := url.URL{Scheme: "file", Path: filepath.Join(data, "oryn.db"), RawQuery: "mode=ro&_pragma=query_only(1)"}
	db, err := sql.Open("sqlite", u.String())
	if err != nil {
		return err
	}
	defer db.Close()
	var schema int
	if err = db.QueryRow("select max(version_id) from goose_db_version where is_applied=1").Scan(&schema); err != nil {
		return err
	}
	if schema != expected {
		return fmt.Errorf("库号 %d 不是预期的 %d", schema, expected)
	}
	return nil
}

func pressure() error {
	b, err := os.ReadFile("/proc/pressure/io")
	if err != nil {
		return err
	}
	for line := range bytes.Lines(b) {
		if bytes.HasPrefix(line, []byte("full avg10=")) {
			v, err := strconv.ParseFloat(strings.TrimPrefix(strings.Fields(string(line))[1], "avg10="), 64)
			if err == nil && v >= 0 && v < 5 {
				return nil
			}
			break
		}
	}
	return errors.New("磁盘压力未确认低于 5%")
}

func (p *upgradePlan) preflight() (disks, error) {
	var list disks
	if err := p.validate(); err != nil {
		return list, err
	}
	if err := p.verifyEngine(); err != nil {
		return list, err
	}
	if err := pressure(); err != nil {
		return list, err
	}
	if err := p.health(p.OldVersion); err != nil {
		return list, err
	}
	if err := liveSchema(p.Cold.Data, p.Cold.Schema); err != nil {
		return list, err
	}
	if err := verified(p.DiskList, p.DiskListSHA256, &list); err != nil {
		return list, err
	}
	if err := checkDisks(p.DiskList, p.DiskListSHA256); err != nil {
		return list, err
	}
	for _, ref := range []reference{list.Live, list.New, list.Saved} {
		for _, f := range p.Files {
			if f.Next == ref.Path {
				return list, errors.New("根盘与程序暂存路径重叠")
			}
		}
		for _, root := range p.Cold.paths() {
			if ref.Path == root || strings.HasPrefix(ref.Path, root+"/") {
				return list, errors.New("根盘必须单独预验，不与普通冷备混存")
			}
		}
	}
	// 系统自带的 Restart=always 会把一次人工批准变成无限次试开新库。
	// 窗口内由管理员提前装好临时覆盖，验收结束才恢复重启策略。
	for _, unit := range []string{p.ControlUnit, p.Cold.UpgradeUnit} {
		restart, err := tool(10*time.Second, "", "systemctl", "show", unit, "-p", "Restart", "--value")
		if err != nil || restart != "no" {
			return list, fmt.Errorf("%s 必须显式设置 Restart=no", unit)
		}
	}
	for _, unit := range p.Cold.Units {
		if _, err := tool(10*time.Second, "", "systemctl", "is-active", "--quiet", unit); err != nil {
			return list, fmt.Errorf("服务未活动：%s", unit)
		}
	}
	for _, id := range []string{p.OldImage, p.NewImage} {
		out, err := tool(10*time.Second, "", "docker", "image", "inspect", "-f", "{{.Id}}", id)
		if err != nil || out != id {
			return list, errors.New("未找到核准镜像")
		}
	}
	if err := p.memoryReady(); err != nil {
		return list, err
	}
	if err := room(filepath.Dir(p.Cold.Backup), p.MinBackupBytes, p.Cold.ReserveBytes); err != nil {
		return list, err
	}
	if err := room(filepath.Dir(p.RunDir), p.MinBackupBytes, p.Cold.ReserveBytes); err != nil {
		return list, err
	}
	for _, f := range p.Files {
		if err := f.check(); err != nil {
			return list, err
		}
	}
	return list, checkGate(p.Cold.Data, p.Gate, time.Now())
}

func (f exchange) check() error {
	for path, want := range map[string]string{f.Live: f.OldSHA256, f.Next: f.NewSHA256} {
		h, err := hashFile(path)
		if err != nil {
			return err
		}
		if h != want {
			return fmt.Errorf("程序或配置摘要不符：%s", path)
		}
	}
	var a, b unix.Stat_t
	if unix.Stat(f.Live, &a) != nil || unix.Stat(f.Next, &b) != nil || a.Dev != b.Dev || a.Ino == b.Ino || a.Mode != b.Mode || a.Uid != b.Uid || a.Gid != b.Gid {
		return errors.New("程序或配置不可同盘交换或权限不匹配")
	}
	return nil
}

func (p *upgradePlan) memoryReady() error {
	s, err := tool(10*time.Second, "", "docker", "inspect", "--format", "{{.State.Health.Status}}", p.MemoryContainer)
	if err != nil || s != "healthy" {
		return errors.New("记忆 API 仍未就绪")
	}
	return nil
}
