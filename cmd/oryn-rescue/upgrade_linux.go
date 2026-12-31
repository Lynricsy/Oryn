//go:build linux

package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Lynricsy/Oryn/internal/store"
	"golang.org/x/sys/unix"
)

// 不自动接管中断的升级；RunDir 既是本次执行锁，也是独立终端可读的追加式日志。
type cutover struct {
	*upgradePlan
	list                                              disks
	steps                                             int
	closed, memoryStopped, stopping, crossed, serving bool
	down                                              time.Time
	switched                                          []exchange
	reader                                            stopReader
	proof                                             *stopProof
}

type event struct {
	Step    string
	Time    time.Time
	Crossed bool
}

type upgradeError struct {
	outcome string
	err     error
}

func (e *upgradeError) Error() string { return fmt.Sprintf("%s: %v", e.outcome, e.err) }
func (e *upgradeError) Unwrap() error { return e.err }

type result struct {
	event
	Proof *stopProof `json:",omitempty"`
}

// 在发布结果前再次核实，而不是把较早观测的状态当作最终结论。
func (u *cutover) finish(outcome string, cause error) error {
	switch outcome {
	case "HOLD_STOPPED":
		if err := u.verifyStop(u.proof.Stage+"，发布结果前", nil); err != nil {
			outcome = "HOLD_BLOCKED"
			cause = errors.Join(cause, err)
		}
	case "HOLD_RUNNING", "UPGRADED", "ROLLED_BACK", "CANCELLED":
		if err := u.verifyServing(outcome); err != nil {
			outcome = "PARTIAL"
			cause = errors.Join(cause, err)
		}
	}
	v := result{event{outcome, time.Now(), u.crossed}, u.proof}
	if err := publish(filepath.Join(u.RunDir, "result.json"), v); err != nil {
		return fmt.Errorf("结果未落盘，按未确认状态接管：%w", errors.Join(cause, err))
	}
	if err := json.NewEncoder(os.Stderr).Encode(v); err != nil {
		cause = errors.Join(cause, err)
	}
	if cause != nil {
		return &upgradeError{outcome, cause}
	}
	return nil
}

func (u *cutover) verifyServing(outcome string) error {
	if !u.serving || u.closed {
		return errors.New("尚未完成开放入口")
	}
	tables, err := tool(10*time.Second, "", "nft", "list", "tables")
	if err != nil {
		return err
	}
	for line := range strings.Lines(tables) {
		if strings.TrimSpace(line) == "table inet oryn_upgrade_gate" {
			return errors.New("升级拦截表仍存在")
		}
	}
	for _, unit := range u.Cold.Units {
		if err := units("is-active", unit); err != nil {
			return fmt.Errorf("%s 未能确认活动：%w", unit, err)
		}
		pid, err := tool(10*time.Second, "", "systemctl", "show", unit, "-p", "MainPID", "--value")
		n, parseErr := strconv.Atoi(pid)
		if err != nil || parseErr != nil || n <= 1 {
			return fmt.Errorf("%s 没有可核实的主进程", unit)
		}
		if err := unix.Kill(n, 0); err != nil {
			return fmt.Errorf("%s 主进程 %d 不可核实：%w", unit, n, err)
		}
	}
	if err := u.memoryReady(); err != nil {
		return err
	}
	version, schema := u.OldVersion, u.Cold.Schema
	if outcome == "UPGRADED" || outcome == "HOLD_RUNNING" {
		version, schema = u.NewVersion, u.NewSchema
	}
	if err := u.health(version); err != nil {
		return err
	}
	return liveSchema(u.Cold.Data, schema)
}

func (u *cutover) record(step string) error {
	u.steps++
	fmt.Println(time.Now().Format(time.RFC3339), step)
	return publish(filepath.Join(u.RunDir, fmt.Sprintf("%03d-%s.json", u.steps, step)), event{step, time.Now(), u.crossed})
}

func (u *cutover) fence(enable bool) error {
	const table = "inet oryn_upgrade_gate"
	rule := "delete table " + table + "\n"
	if enable {
		var ports []string
		for _, port := range u.Ports {
			ports = append(ports, strconv.Itoa(port))
		}
		// 只在本机放行健康探针。用 create 保证绝不接管另一轮留下的表。
		rule = "create table " + table + "\nadd chain " + table + " input { type filter hook input priority -10; policy accept; }\n" +
			"add rule " + table + " input iifname lo ip saddr 127.0.0.2 tcp dport " + strconv.Itoa(u.HealthPort) + " accept\n" +
			"add rule " + table + " input tcp dport { " + strings.Join(ports, ", ") + " } reject with tcp reset\n"
	}
	if _, err := tool(10*time.Second, rule, "nft", "-f", "-"); err != nil {
		return err
	}
	u.closed = enable
	return nil
}

func units(action string, names ...string) error {
	_, err := tool(150*time.Second, "", "systemctl", append([]string{action}, names...)...)
	return err
}

func (u *cutover) idle() error {
	return u.reader.inspect("切换前停净", u.Cold.Data, u.Cold.Units, nil).err()
}

func (u *cutover) checkWindow(closing bool) error {
	if err := checkGate(u.Cold.Data, u.Gate, time.Now()); err != nil {
		return err
	}
	if err := pressure(); err != nil {
		return err
	}
	return u.window(time.Now(), closing)
}

func (u *cutover) markBeforeOpen(step string) error {
	if time.Since(u.down) >= time.Duration(u.BudgetSeconds)*time.Second {
		return errors.New("已达到停机预算")
	}
	return u.record(step)
}

func (u *cutover) startControl(version string, schema int) error {
	if err := units("start", u.ControlUnit); err != nil {
		return err
	}
	return waitFor(u.HealthSeconds, func() error {
		if err := u.health(version); err != nil {
			return err
		}
		return liveSchema(u.Cold.Data, schema)
	})
}

func waitFor(seconds int, check func() error) error {
	end := time.Now().Add(time.Duration(seconds) * time.Second)
	for {
		err := check()
		if err == nil || !time.Now().Before(end) {
			return err
		}
		time.Sleep(time.Second)
	}
}

// 不依赖 Oryn 网关。开放后任何服务未恢复都只能报 PARTIAL，不能再交换程序。
func (u *cutover) reopen() error {
	if u.closed {
		if err := u.fence(false); err != nil {
			return err
		}
	}
	u.serving = true
	var failures []error
	if u.stopping {
		if err := units("start", u.ProviderUnits...); err != nil {
			failures = append(failures, err)
		}
	}
	if u.memoryStopped {
		if _, err := tool(90*time.Second, "", "docker", "start", u.MemoryContainer); err != nil {
			failures = append(failures, err)
		} else if err := waitFor(u.HealthSeconds, u.memoryReady); err != nil {
			failures = append(failures, err)
		}
	}
	return errors.Join(failures...)
}

func swapPaths(a, b string) error {
	return unix.Renameat2(unix.AT_FDCWD, a, unix.AT_FDCWD, b, unix.RENAME_EXCHANGE)
}

func syncSwap(f exchange) error {
	return errors.Join(syncPath(filepath.Dir(f.Live)), syncPath(filepath.Dir(f.Next)))
}

func (u *cutover) switchFiles() error {
	if err := u.markBeforeOpen("switching"); err != nil {
		return err
	}
	for _, f := range u.Files {
		if err := f.check(); err != nil {
			return err
		}
		if err := swapPaths(f.Live, f.Next); err != nil {
			return err
		}
		u.switched = append(u.switched, f)
		if err := syncSwap(f); err != nil {
			return err
		}
	}
	// 只在最后一刻换盘。硬链接等任一身份变化都作废，拒绝重新扫描或自动刷新。
	if err := checkDisks(u.DiskList, u.DiskListSHA256); err != nil {
		return err
	}
	f := exchange{Live: u.list.Live.Path, Next: u.list.New.Path}
	if err := swapPaths(f.Live, f.Next); err != nil {
		return err
	}
	u.switched = append(u.switched, f)
	return syncSwap(f)
}

func validateCopy(db *sql.DB) error {
	rows, err := db.Query("PRAGMA foreign_key_check")
	if err != nil {
		return err
	}
	defer rows.Close()
	if rows.Next() {
		return errors.New("试迁移副本有外键错误")
	}
	return rows.Err()
}

// 只迁移已校验的冷备库的另一份副本。不开监听，不启动调度、Bot 或供应端。
func (u *cutover) migrateCopy() error {
	trial := filepath.Join(u.RunDir, "trial")
	if err := os.Mkdir(trial, 0700); err != nil {
		return err
	}
	src := filepath.Join(savedPath(u.Cold.Backup, 0), "oryn.db")
	if _, err := tool(300*time.Second, "", "cp", "--reflink=auto", "--", src, filepath.Join(trial, "oryn.db")); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Second)
	defer cancel()
	s, err := store.Open(ctx, trial)
	if err != nil {
		return fmt.Errorf("副本升级失败：%w", err)
	}
	if err := errors.Join(validateCopy(s.DB), s.Close()); err != nil {
		return err
	}
	return checkDB(trial, u.NewSchema)
}

func (u *cutover) forward() error {
	for end := time.Now().Add(time.Duration(u.QuietSeconds) * time.Second); time.Now().Before(end); {
		if err := u.checkWindow(true); err != nil {
			return err
		}
		time.Sleep(time.Second)
	}
	if err := u.health(u.OldVersion); err != nil {
		return err
	}
	if err := u.memoryReady(); err != nil {
		return err
	}
	if err := u.record("closing"); err != nil {
		return err
	}
	if err := checkDisks(u.DiskList, u.DiskListSHA256); err != nil {
		return err
	}
	if err := u.checkWindow(true); err != nil {
		return err
	}
	if err := u.fence(true); err != nil {
		return err
	}
	for range 3 {
		time.Sleep(time.Second)
		if err := u.checkWindow(false); err != nil {
			return err
		}
	}
	u.memoryStopped = true
	if _, err := tool(90*time.Second, "", "docker", "stop", "--time", "75", u.MemoryContainer); err != nil {
		return err
	}
	if err := u.record("stopping"); err != nil {
		return err
	}
	if err := u.checkWindow(false); err != nil {
		return err
	}
	u.stopping = true
	u.down = time.Now()
	if err := units("stop", u.ControlUnit); err != nil {
		return err
	}
	if err := units("stop", u.ProviderUnits...); err != nil {
		return err
	}
	if err := u.idle(); err != nil {
		return err
	}
	if err := checkGate(u.Cold.Data, u.Gate, time.Now()); err != nil {
		return err
	}
	if err := liveSchema(u.Cold.Data, u.Cold.Schema); err != nil {
		return err
	}
	if err := u.markBeforeOpen("backup"); err != nil {
		return err
	}
	u.Cold.Root = &rootRecovery{Live: u.list.Live.Path, Next: u.list.New.Path, Saved: u.list.Saved.Path, OldSHA256: u.list.OldSHA256, NewSHA256: u.list.NewSHA256}
	if err := coldBackup(u.Cold, u.idle); err != nil {
		return err
	}
	if err := u.markBeforeOpen("trial"); err != nil {
		return err
	}
	if err := u.migrateCopy(); err != nil {
		return err
	}
	if err := u.idle(); err != nil {
		return err
	}
	if err := u.switchFiles(); err != nil {
		return err
	}
	if err := u.idle(); err != nil {
		return err
	}
	if err := u.markBeforeOpen("crossing"); err != nil {
		return err
	}
	u.crossed = true
	if err := u.startControl(u.NewVersion, u.NewSchema); err != nil {
		return err
	}
	if err := u.record("opening"); err != nil {
		return err
	}
	return u.reopen()
}

// HOLD_STOPPED 只表示报告前已验证停净，不代表另存成功。即使 stop 返回零，
// 仍可能存在其他单元启动、挂起的作业或独立进程持有库句柄。
func (u *cutover) verifyStop(stage string, stopErr error) error {
	u.proof = u.reader.inspect(stage, u.Cold.Data, u.Cold.Units, stopErr)
	return errors.Join(stopErr, u.proof.err())
}

func (u *cutover) held(stage string, cause, stopErr error) (string, error) {
	if err := u.verifyStop(stage, stopErr); err != nil {
		return "HOLD_BLOCKED", errors.Join(cause, err)
	}
	return "HOLD_STOPPED", cause
}

func (u *cutover) failed() (string, error) {
	if u.serving {
		return "PARTIAL", nil
	}
	if !u.stopping {
		if err := u.reopen(); err != nil {
			return "PARTIAL", err
		}
		return "CANCELLED", nil
	}
	if u.crossed {
		// 开过库后不做任何反向交换。先停净，留存完整的新数据，再只试一次新版。
		if err := u.record("holding"); err != nil {
			fmt.Fprintln(os.Stderr, "记录另存阶段失败：", err)
		}
		if err := u.verifyStop("另存前停止全部写入者", units("stop", u.Cold.Units...)); err != nil {
			return "HOLD_BLOCKED", err
		}
		sum, n, err := fingerprint(u.Cold.Data)
		if err != nil {
			return u.held("另存指纹失败后", err, nil)
		}
		if err := room(u.RunDir, n, u.Cold.ReserveBytes); err != nil {
			return u.held("另存空间不足后", err, nil)
		}
		if err := copyChecked(u.Cold.Data, filepath.Join(u.RunDir, "hold"), sum); err != nil {
			return u.held("另存副本失败后", err, nil)
		}
		if err := u.verifyStop("另存后、重试前", nil); err != nil {
			return "HOLD_BLOCKED", err
		}
		if err := publish(filepath.Join(u.RunDir, "hold.json"), sum); err != nil {
			return u.held("写入另存回执失败后", err, nil)
		}
		if err := u.startControl(u.NewVersion, u.NewSchema); err != nil {
			stopErr := units("stop", u.ControlUnit)
			return u.held("新版重试失败后再次停止", err, stopErr)
		}
		u.proof = nil
		if err := u.reopen(); err != nil {
			return "PARTIAL", err
		}
		return "HOLD_RUNNING", nil
	}
	// 即使是工作盘空间耗尽导致日志落盘失败，也必须尝试恢复旧服务。
	if err := u.record("rolling_back"); err != nil {
		fmt.Fprintln(os.Stderr, "记录回退阶段失败：", err)
	}
	if err := u.verifyStop("换回旧程序前", units("stop", u.Cold.Units...)); err != nil {
		return "ROLLBACK_BLOCKED", err
	}
	u.proof = nil
	for _, f := range slices.Backward(u.switched) {
		if err := swapPaths(f.Live, f.Next); err != nil {
			return "ROLLBACK_INCOMPLETE", err
		}
		if err := syncSwap(f); err != nil {
			return "ROLLBACK_INCOMPLETE", err
		}
	}
	if err := u.startControl(u.OldVersion, u.Cold.Schema); err != nil {
		return "ROLLBACK_INCOMPLETE", err
	}
	if err := u.reopen(); err != nil {
		return "PARTIAL", err
	}
	return "ROLLED_BACK", nil
}

func executeUpgrade(file, want string, apply bool) error {
	var p upgradePlan
	if err := verified(file, want, &p); err != nil {
		return err
	}
	list, err := p.preflight()
	if err != nil {
		return err
	}
	if !apply {
		fmt.Println("只读检查通过，未触发升级")
		return nil
	}
	if err := p.window(time.Now(), true); err != nil {
		return err
	}
	pid, err := tool(10*time.Second, "", "systemctl", "show", p.Cold.UpgradeUnit, "-p", "MainPID", "--value")
	if err != nil || pid != strconv.Itoa(os.Getpid()) {
		return errors.New("仅允许由指定升级单元直接执行")
	}
	if err := os.Mkdir(p.RunDir, 0700); err != nil {
		return err
	}
	if err := syncPath(filepath.Dir(p.RunDir)); err != nil {
		return err
	}
	u := cutover{upgradePlan: &p, list: list}
	if err := u.record("checking"); err != nil {
		return err
	}
	outcome := "UPGRADED"
	err = u.forward()
	if err != nil {
		var stopErr error
		outcome, stopErr = u.failed()
		err = errors.Join(err, stopErr)
	}
	return u.finish(outcome, err)
}
