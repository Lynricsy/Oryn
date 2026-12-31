//go:build linux

package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Lynricsy/Oryn/internal/store"
)

func TestHoldRequiresVerifiedStop(t *testing.T) {
	cause := errors.New("新版重试失败")
	stop := errors.New("停止命令失败")
	busy := errors.New("独立进程仍在占库")
	for _, tc := range []struct {
		name       string
		stop, idle error
		want       string
	}{
		{"已确认停净", nil, nil, "HOLD_STOPPED"},
		{"停止失败但复查空闲", stop, nil, "HOLD_BLOCKED"},
		{"停止成功但仍占库", nil, busy, "HOLD_BLOCKED"},
		{"停止和复查均失败", stop, busy, "HOLD_BLOCKED"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			status, err := holdOutcome(cause, tc.stop, tc.idle)
			if status != tc.want || !errors.Is(err, cause) ||
				tc.stop != nil && !errors.Is(err, tc.stop) ||
				tc.idle != nil && !errors.Is(err, tc.idle) {
				t.Fatalf("状态=%s，故障=%v", status, err)
			}
		})
	}
}

func TestFailedHoldDoesNotCopyUntilStopped(t *testing.T) {
	for _, mode := range []string{"stop-error", "pending-job"} {
		t.Run(mode, func(t *testing.T) {
			d := t.TempDir()
			// 只替代 systemctl，测试不会接触宿主机服务。
			const script = `#!/bin/sh
case "$1" in
stop) test "$MODE" != stop-error ;;
show) printf 'LoadState=loaded\nActiveState=inactive\nMainPID=0\nControlPID=0\nJob=123\n' ;;
*) exit 2 ;;
esac
`
			must(t, os.WriteFile(filepath.Join(d, "systemctl"), []byte(script), 0700))
			t.Setenv("PATH", d)
			t.Setenv("MODE", mode)
			u := cutover{upgradePlan: &upgradePlan{RunDir: d, Cold: config{Data: d, Units: []string{"test.service"}}}, stopping: true, crossed: true}
			status, err := u.failed()
			if status != "HOLD_BLOCKED" || err == nil {
				t.Fatalf("状态=%s，故障=%v", status, err)
			}
			for _, name := range []string{"hold", "hold.json"} {
				if _, err := os.Stat(filepath.Join(d, name)); !os.IsNotExist(err) {
					t.Fatalf("未停净时创建了 %s 或无法确认：%v", name, err)
				}
			}
		})
	}
}

func TestAbsoluteWindow(t *testing.T) {
	start := time.Date(2030, 1, 2, 16, 3, 0, 0, time.FixedZone("east", 8*3600))
	p := upgradePlan{Start: start, CloseBefore: start.Add(2 * time.Minute), StopBefore: start.Add(7 * time.Minute)}
	for _, tc := range []struct {
		at                time.Time
		canClose, canStop bool
	}{
		{start.Add(-1), false, false}, {start.UTC(), true, true}, {p.CloseBefore, false, true}, {p.StopBefore.Add(-1), false, true}, {p.StopBefore, false, false},
	} {
		if (p.window(tc.at, true) == nil) != tc.canClose || (p.window(tc.at, false) == nil) != tc.canStop {
			t.Fatal(tc.at)
		}
	}
}

func TestRejectUnsafePlans(t *testing.T) {
	d := t.TempDir()
	live := filepath.Join(d, "app")
	must(t, os.WriteFile(live, []byte("old"), 0700))
	data := filepath.Join(d, "data")
	must(t, os.Mkdir(data, 0700))
	start := time.Now()
	h := digest([]byte("example"))
	base := upgradePlan{Commit: strings.Repeat("f", 40), EngineSHA256: h, DiskListSHA256: h,
		Start: start, CloseBefore: start.Add(time.Minute), StopBefore: start.Add(2 * time.Minute), BudgetSeconds: 60, HealthSeconds: 1, QuietSeconds: 10,
		Gate: gatePolicy{ScheduleGuardSeconds: 120}, ControlUnit: "control.service", ProviderUnits: []string{"provider.service"},
		RunDir: filepath.Join(d, "run"), OldVersion: "old", NewVersion: "new", NewSchema: 2, MinBackupBytes: 1024,
		Cold:  config{Data: data, Schema: 1, ReserveBytes: 1024, Files: []string{live}, Backup: filepath.Join(d, "backup"), Units: []string{"control.service", "provider.service"}, UpgradeUnit: "change.service"},
		Ports: []int{14567}, HealthPort: 14567, RescuePort: 23, MemoryContainer: "memory", OldImage: "sha256:" + h, NewImage: "sha256:" + digest([]byte("new")),
		Files: []exchange{{Live: live, Next: live + ".next", OldSHA256: h, NewSHA256: h}}}
	must(t, base.validate())
	for name, change := range map[string]func(*upgradePlan){
		"blocks rescue":           func(p *upgradePlan) { p.RescuePort = p.HealthPort },
		"partial backup":          func(p *upgradePlan) { p.Cold.Files = []string{d + "/absent"} },
		"unaccounted writer":      func(p *upgradePlan) { p.Cold.Units = p.Cold.Units[:1] },
		"no time":                 func(p *upgradePlan) { p.Start = time.Time{} },
		"in data dir":             func(p *upgradePlan) { p.RunDir = filepath.Join(data, "upgrade") },
		"arbitrary root pointer":  func(p *upgradePlan) { p.Cold.Root = &rootRecovery{} },
		"missing schedule margin": func(p *upgradePlan) { p.Gate.ScheduleGuardSeconds = 1 },
	} {
		t.Run(name, func(t *testing.T) {
			p := base
			change(&p)
			if p.validate() == nil {
				t.Fatal("危险计划被接受")
			}
		})
	}
	plan := filepath.Join(d, "plan.json")
	must(t, os.WriteFile(plan, []byte(`{"inject":"bypass"}`), 0600))
	if err := executeUpgrade(plan, digest([]byte(`{"inject":"bypass"}`)), true); err == nil || !strings.Contains(err.Error(), "unknown field") {
		t.Fatal(err)
	}
	if err := run([]string{"upgrade", plan, h}); err == nil {
		t.Fatal("未确认的切换已发出")
	}
}

func TestRecoveryRootDirection(t *testing.T) {
	requireMountID(t)
	d := t.TempDir()
	r := rootRecovery{d + "/live", d + "/next", d + "/saved", digest([]byte("old")), digest([]byte("new"))}
	for path, body := range map[string]string{r.Live: "old", r.Next: "new", r.Saved: "old"} {
		must(t, os.WriteFile(path, []byte(body), 0600))
	}
	if x, err := r.inspect(); err != nil || x != nil {
		t.Fatal("未切换前不能反向交换", err)
	}
	must(t, swapPaths(r.Live, r.Next))
	x, err := r.inspect()
	must(t, err)
	if x == nil {
		t.Fatal("未识别已切换的根盘")
	}
	must(t, x.exchange())
	if x, err := r.inspect(); err != nil || x != nil {
		t.Fatal("恢复后再次交换", err)
	}
	must(t, os.WriteFile(r.Saved, []byte("bad"), 0600))
	if _, err := r.inspect(); err == nil {
		t.Fatal("放过损坏的根盘备份")
	}
}

func TestTrialUsesAnotherCopy(t *testing.T) {
	d := t.TempDir()
	src := savedPath(d, 0)
	s, err := store.Open(context.Background(), src)
	must(t, err)
	var schema int
	must(t, s.DB.QueryRow("select max(version_id) from goose_db_version where is_applied=1").Scan(&schema))
	must(t, s.Close())
	before, _, err := fingerprint(src)
	must(t, err)
	u := cutover{upgradePlan: &upgradePlan{RunDir: t.TempDir(), NewSchema: schema, Cold: config{Backup: d}}}
	must(t, u.migrateCopy())
	after, _, err := fingerprint(src)
	must(t, err)
	if before != after {
		t.Fatal("试运行修改了冷备")
	}
	if err := checkDB(filepath.Join(u.RunDir, "trial"), schema+1); err == nil {
		t.Fatal("错误迁移号不应通过")
	}
}
