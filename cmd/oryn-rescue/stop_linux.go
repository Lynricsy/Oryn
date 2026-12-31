//go:build linux

package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

// 记录判断依据，不收集命令行、环境、消息正文或密钥。PID 只代表核查当时。
type stopProof struct {
	At          time.Time
	Stage       string
	Confirmed   []string
	Unconfirmed []string
	Holders     []int
}

func (p *stopProof) add(label string, err error) {
	if err != nil {
		p.Unconfirmed = append(p.Unconfirmed, label+"："+err.Error())
		return
	}
	p.Confirmed = append(p.Confirmed, label)
}

func (p *stopProof) err() error {
	if len(p.Unconfirmed) == 0 {
		return nil
	}
	return fmt.Errorf("%s 未确认停净：%s", p.Stage, strings.Join(p.Unconfirmed, "；"))
}

// 零值使用当前机；这些路径不是配置字段，测试可提供独立的文件系统视图。
type stopReader struct {
	proc, cgroups string
	timeout       time.Duration
}

func (r stopReader) inspect(stage, data string, names []string, stopErr error) *stopProof {
	if r.proc == "" {
		r.proc = "/proc"
	}
	if r.cgroups == "" {
		r.cgroups = "/sys/fs/cgroup"
	}
	if r.timeout == 0 {
		r.timeout = 30 * time.Second
	}
	ctx, cancel := context.WithTimeout(context.Background(), r.timeout)
	defer cancel()
	p := &stopProof{Stage: stage, At: time.Now()}
	if stopErr != nil {
		p.add("停止命令", stopErr)
	}
	for _, unit := range names {
		p.add(unit, r.unitIdle(ctx, unit))
	}
	holders, err := r.openers(ctx, data)
	p.Holders = holders
	if len(holders) > 0 {
		err = errors.Join(err, fmt.Errorf("进程 %v 仍占用数据库，拒绝操作", holders))
	}
	p.add("数据库及日志文件", err)
	if ctx.Err() != nil {
		p.add("核查时限", ctx.Err())
	}
	return p
}

func (r stopReader) unitIdle(ctx context.Context, unit string) error {
	if !strings.HasSuffix(unit, ".service") || strings.ContainsAny(unit, "\n /?*[]") || strings.HasPrefix(unit, "-") {
		return errors.New("无效单元名")
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "systemctl", "show", "--all", "--property=LoadState,ActiveState,MainPID,ControlPID,Job,ControlGroup", unit)
	cmd.WaitDelay = time.Second
	out, err := cmd.Output()
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err != nil {
		return fmt.Errorf("状态查询失败：%w", err)
	}
	props := map[string]string{}
	for line := range strings.Lines(string(out)) {
		if k, v, ok := strings.Cut(strings.TrimSpace(line), "="); ok {
			props[k] = v
		}
	}
	job, hasJob := props["Job"]
	cg, hasGroup := props["ControlGroup"]
	if !hasJob || !hasGroup || props["LoadState"] != "loaded" || (props["ActiveState"] != "inactive" && props["ActiveState"] != "failed") || props["MainPID"] != "0" || props["ControlPID"] != "0" || job != "" {
		return fmt.Errorf("未确认停净（状态=%s 主PID=%s 控制PID=%s 作业=%s）", props["ActiveState"], props["MainPID"], props["ControlPID"], job)
	}
	// cgroup v2 的 populated 含子组。不能只看主进程，退出后孙进程仍可能活着。
	if _, err := os.Stat(filepath.Join(r.cgroups, "cgroup.controllers")); err != nil {
		return fmt.Errorf("无法确认 cgroup v2：%w", err)
	}
	if cg == "" {
		return nil
	} // systemd 已释放该单元的进程组
	if !filepath.IsAbs(cg) || filepath.Clean(cg) != cg || cg == "/" {
		return errors.New("进程组路径异常")
	}
	dir := filepath.Join(r.cgroups, cg)
	events, err := os.ReadFile(filepath.Join(dir, "cgroup.events"))
	if errors.Is(err, fs.ErrNotExist) {
		if _, statErr := os.Stat(dir); errors.Is(statErr, fs.ErrNotExist) {
			return nil
		}
	}
	if err != nil {
		return fmt.Errorf("无法核对进程组：%w", err)
	}
	for line := range strings.Lines(string(events)) {
		if strings.TrimSpace(line) == "populated 0" {
			return nil
		}
	}
	return errors.New("进程组仍有进程或没有空组证明")
}

// 同一个 inode 可从不同路径打开。还要检查已关闭 fd、但仍保留映射的进程。
func (r stopReader) openers(ctx context.Context, data string) ([]int, error) {
	var files []os.FileInfo
	for _, suffix := range []string{"", "-wal", "-shm", "-journal"} {
		info, err := os.Stat(filepath.Join(data, "oryn.db") + suffix)
		if suffix != "" && errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		files = append(files, info)
	}
	procs, err := os.ReadDir(r.proc)
	if err != nil {
		return nil, err
	}
	var holders []int
	var incomplete error
	for _, proc := range procs {
		pid, err := strconv.Atoi(proc.Name())
		if err != nil {
			continue
		}
		if err := ctx.Err(); err != nil {
			return holders, err
		}
		base := filepath.Join(r.proc, proc.Name())
		used, err := usesFiles(ctx, base, files)
		if used {
			holders = append(holders, pid)
		}
		if err != nil && incomplete == nil {
			if _, statErr := os.Stat(base); errors.Is(statErr, fs.ErrNotExist) {
				continue
			}
			incomplete = fmt.Errorf("PID %d 检查不完整：%w", pid, err)
		}
	}
	return holders, incomplete
}

func usesFiles(ctx context.Context, base string, files []os.FileInfo) (bool, error) {
	dir := filepath.Join(base, "fd")
	fds, err := os.ReadDir(dir)
	if err != nil {
		return false, err
	}
	for _, fd := range fds {
		if err := ctx.Err(); err != nil {
			return false, err
		}
		info, err := os.Stat(filepath.Join(dir, fd.Name()))
		if errors.Is(err, fs.ErrNotExist) || errors.Is(err, unix.ESRCH) {
			continue
		}
		if err != nil {
			return false, err
		}
		for _, file := range files {
			if os.SameFile(file, info) {
				return true, nil
			}
		}
	}
	maps, err := os.Open(filepath.Join(base, "maps"))
	if err != nil {
		return false, err
	}
	defer maps.Close()
	scan := bufio.NewScanner(maps)
	for scan.Scan() {
		if err := ctx.Err(); err != nil {
			return false, err
		}
		// 只比较设备号和 inode，不保留映射内容或文件名。
		fields := strings.Fields(scan.Text())
		if len(fields) < 5 {
			return false, errors.New("无法解析文件映射")
		}
		if fields[4] == "0" {
			continue
		}
		ino, err := strconv.ParseUint(fields[4], 10, 64)
		if err != nil {
			return false, errors.New("无法解析映射 inode")
		}
		for _, file := range files {
			if ino != file.Sys().(*syscall.Stat_t).Ino {
				continue
			}
			major, minor, ok := strings.Cut(fields[3], ":")
			if !ok {
				return false, errors.New("无法解析映射设备号")
			}
			ma, e1 := strconv.ParseUint(major, 16, 32)
			mi, e2 := strconv.ParseUint(minor, 16, 32)
			if e1 != nil || e2 != nil {
				return false, errors.New("无法解析映射设备号")
			}
			if unix.Mkdev(uint32(ma), uint32(mi)) == uint64(file.Sys().(*syscall.Stat_t).Dev) {
				return true, nil
			}
		}
	}
	return false, scan.Err()
}
