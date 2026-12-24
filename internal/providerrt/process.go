package providerrt

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"syscall"
	"time"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/childproc"
	"github.com/Lynricsy/Oryn/internal/config"
)

// Process 驱动（仅测试）：把 `orbd run` 作为本机子进程启动，HOME = 每 orb 一个目录；
// freeze = SIGSTOP / SIGCONT，stop = SIGTERM，snapshot = 复制 HOME 目录。
//
// 目录布局：<Root>/orbs/<orbId>/home、<Root>/orbs/<orbId>/orbd.log、<Root>/snapshots/<snapshotId>。
// Agent 沙箱（M30）另有 <Root>/orbs/<orbId>/link/link.sock（link 中继）、created-network 与 network（当前网络模式，只是记录）。
type Process struct {
	Root    string
	OrbdBin string
	Types   map[string]config.DockerType
	Default string
	// StopTimeout 是 SIGTERM 后等待退出的时长，超时 SIGKILL。
	StopTimeout time.Duration

	mu     sync.Mutex
	procs  map[string]*orbProc
	relays relaySet
}

type orbProc struct {
	cmd    *exec.Cmd
	done   chan struct{}
	frozen bool
}

// NewProcess 创建 process 驱动。root 为空时取环境变量 ORYN_PROCESS_ROOT，再缺省为临时目录下的 oryn-process；
// orbdBin 为空时取 ORYN_ORBD_BIN，再缺省为 PATH 中的 orbd。
func NewProcess(root, orbdBin string, dc config.Docker) *Process {
	if root == "" {
		root = os.Getenv("ORYN_PROCESS_ROOT")
	}
	if root == "" {
		root = filepath.Join(os.TempDir(), "oryn-process")
	}
	if orbdBin == "" {
		orbdBin = os.Getenv("ORYN_ORBD_BIN")
	}
	if orbdBin == "" {
		orbdBin = "orbd"
	}
	types := dc.Types
	if len(types) == 0 {
		types = config.DefaultDockerTypes()
	}
	def := dc.DefaultType
	if def == "" {
		def = "medium"
	}
	return &Process{Root: root, OrbdBin: orbdBin, Types: types, Default: def, StopTimeout: 30 * time.Second, procs: map[string]*orbProc{}}
}

// Info 实现 Driver。
func (p *Process) Info() Info {
	return Info{
		Driver:       apigen.Process,
		Capabilities: apigen.ProviderCapabilities{Freeze: true, Snapshot: true, Sandbox: new(true), MustExist: new(true)},
		Types:        typeInfos(p.Types),
		DefaultType:  p.Default,
		BaseImageID:  "process",
		DiskPath:     p.Root,
	}
}

// HomeDir 返回 orb 的 HOME 目录。
func (p *Process) HomeDir(orbID string) string { return filepath.Join(p.Root, "orbs", orbID, "home") }

func (p *Process) snapshotDir(id string) string { return filepath.Join(p.Root, "snapshots", id) }

func (p *Process) orbDir(orbID string) string { return filepath.Join(p.Root, "orbs", orbID) }

// Exec 实现 Driver。
func (p *Process) Exec(ctx context.Context, j Job, out io.Writer) (*apigen.JobResult, error) {
	switch j.Op {
	case "spawn":
		return p.spawn(j, out)
	case "pause":
		return nil, p.pause(j, out)
	case "snapshot":
		dst := p.snapshotDir(j.SnapshotID)
		if _, err := os.Stat(dst); err != nil {
			tmp := dst + ".tmp"
			_ = os.RemoveAll(tmp)
			if err := copyTree(p.HomeDir(j.OrbID), tmp); err != nil {
				return nil, err
			}
			if err := os.Rename(tmp, dst); err != nil {
				return nil, err
			}
		}
		// process 驱动没有基础镜像：快照目录的全部字节都算「多占」。
		n, err := treeBytes(dst)
		if err != nil {
			return nil, err
		}
		return &apigen.JobResult{SnapshotBytes: &n}, nil
	case "delete":
		p.kill(j.OrbID)
		p.relays.drop(j.OrbID)
		if err := os.RemoveAll(p.orbDir(j.OrbID)); err != nil {
			return nil, err
		}
		return nil, p.ledger().drop(j.OrbID)
	case "set_network":
		return nil, p.setNetwork(j)
	case "delete_snapshot":
		return nil, os.RemoveAll(p.snapshotDir(j.SnapshotID))
	}
	return nil, fmt.Errorf("process: 不支持的操作 %q", j.Op)
}

// treeBytes 返回目录下全部普通文件的字节数之和。
func treeBytes(root string) (int64, error) {
	var n int64
	err := filepath.WalkDir(root, func(_ string, d fs.DirEntry, err error) error {
		if err != nil || !d.Type().IsRegular() {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		n += info.Size()
		return nil
	})
	return n, err
}

func (p *Process) running(orbID string) *orbProc {
	pr := p.procs[orbID]
	if pr == nil {
		return nil
	}
	select {
	case <-pr.done:
		delete(p.procs, orbID)
		return nil
	default:
		return pr
	}
}

// snapshotMarker 记录 orb 的 HOME 是从哪个快照复制来的（放在 HOME 之外，orb 内改不到），供之后的 spawn 上报 snapshotUsed。
func (p *Process) snapshotMarker(orbID string) string {
	return filepath.Join(p.Root, "orbs", orbID, "snapshot")
}

// ledger 与 orb 的数据放在同一个根目录下：根目录换错时记录也跟着不见，不会误判成丢失。
func (p *Process) ledger() orbLedger { return orbLedger{dir: filepath.Join(p.Root, "known")} }

// mustExist 同 orbLedger.mustExist；旧控制面没给、又没有记录时照旧新建（这个驱动只用于测试，不补记录）。
func (p *Process) mustExist(j Job) (bool, error) {
	if j.Spawn.MustExist != nil {
		return *j.Spawn.MustExist, nil
	}
	_, ok, err := p.ledger().load(j.OrbID)
	return ok, err
}

// missing 判断一台 HOME 不在的 orb 是真的不在了，还是根目录不对。
func (p *Process) missing(orbID string) error {
	if _, ok, err := p.ledger().load(orbID); err != nil {
		return unavailable(reasonStateUnreadable, "%v", err)
	} else if !ok {
		return unavailable(reasonNotRecorded, "%s has no record of %s", p.Root, orbID)
	}
	return lost(reasonMissing, "%s no longer exists", p.HomeDir(orbID))
}

// spawn 启动或唤醒 orbd。请求了快照时结果带 snapshotUsed（S-P1-1）：首次创建看快照目录是否存在；
// HOME 已存在时看它当初是否从这个快照复制而来。
func (p *Process) spawn(j Job, out io.Writer) (*apigen.JobResult, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if j.Spawn == nil {
		return nil, errors.New("process: spawn 缺少参数")
	}
	snap := ""
	if j.Spawn.SnapshotID != nil {
		snap = *j.Spawn.SnapshotID
	}
	result := func() *apigen.JobResult {
		if snap == "" {
			return nil
		}
		b, err := os.ReadFile(p.snapshotMarker(j.OrbID))
		used := err == nil && string(b) == snap
		return &apigen.JobResult{SnapshotUsed: &used}
	}
	home := p.HomeDir(j.OrbID)
	if pr := p.running(j.OrbID); pr != nil {
		if pr.frozen {
			if err := pr.cmd.Process.Signal(syscall.SIGCONT); err != nil {
				return nil, err
			}
			pr.frozen = false
			fmt.Fprintln(out, "SIGCONT")
		}
		// 与 docker 驱动一致：写入本次轮换后的令牌，再让 orbd 立即用它重建 link。
		if err := writeTokenFile(home, j.Spawn.Env.OrynOrbToken); err != nil {
			return nil, err
		}
		if err := pr.cmd.Process.Signal(syscall.SIGHUP); err != nil {
			return nil, err
		}
		return result(), nil
	}
	_, herr := os.Stat(home)
	if must, err := p.mustExist(j); err != nil {
		return nil, unavailable(reasonStateUnreadable, "%v", err)
	} else if must {
		if errors.Is(herr, fs.ErrNotExist) {
			return nil, p.missing(j.OrbID)
		}
		if herr != nil {
			return nil, unavailable(reasonStateUnreadable, "%v", herr)
		}
	}
	if errors.Is(herr, fs.ErrNotExist) && snap != "" {
		src := p.snapshotDir(snap)
		_, serr := os.Stat(src)
		switch {
		case serr == nil:
			if err := copyTree(src, home); err != nil {
				return nil, fmt.Errorf("process: 从快照恢复: %w", err)
			}
			if err := os.WriteFile(p.snapshotMarker(j.OrbID), []byte(snap), 0o644); err != nil {
				return nil, err
			}
		case errors.Is(serr, fs.ErrNotExist) && j.Spawn.SnapshotOptional != nil && *j.Spawn.SnapshotOptional:
			fmt.Fprintf(out, "oryn: 快照 %s 不存在，改用基础镜像\n", snap)
		case errors.Is(serr, fs.ErrNotExist):
			return nil, fmt.Errorf("process: 快照 %s 不存在", snap)
		default:
			return nil, fmt.Errorf("process: 从快照恢复: %w", serr)
		}
	}
	if err := os.MkdirAll(home, 0o755); err != nil {
		return nil, err
	}
	if err := p.ledger().save(j.OrbID, orbRecord{Store: p.Root, Container: "home"}); err != nil {
		return nil, err
	}
	// orbd 优先读令牌文件：启动前写入（同时覆盖快照里带来的源 orb 令牌）。
	if err := writeTokenFile(home, j.Spawn.Env.OrynOrbToken); err != nil {
		return nil, err
	}
	var sandboxEnv []string
	if sb := j.Spawn.Sandbox; sb != nil {
		var err error
		if sandboxEnv, err = p.prepareSandbox(j.OrbID, string(sb.Network), j.Spawn.Env.OrynURL); err != nil {
			return nil, err
		}
	}
	logf, err := os.OpenFile(filepath.Join(filepath.Dir(home), "orbd.log"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return nil, err
	}
	cmd := exec.Command(p.OrbdBin, "run")
	cmd.Dir = home
	cmd.Env = append(os.Environ(),
		"HOME="+home,
		"ORYN_URL="+j.Spawn.Env.OrynURL,
		"ORYN_ORB_ID="+j.OrbID,
		"ORYN_HOME_ONLY=1",
		"ORYN_ORB_TOKEN="+j.Spawn.Env.OrynOrbToken,
	)
	if c := j.Spawn.OrbCaPem; c != nil && *c != "" {
		cmd.Env = append(cmd.Env, "ORYN_ORB_CA_PEM="+*c)
	}
	cmd.Env = append(cmd.Env, sandboxEnv...)
	cmd.Stdout = logf
	cmd.Stderr = logf
	// 仅测试用的驱动：测试二进制被 pkill / -timeout 杀掉、来不及走 Close 时，orbd（及带 Pdeathsig 的桌面栈、agent）随之退出。
	waited, err := childproc.Start(cmd)
	if err != nil {
		_ = logf.Close()
		return nil, fmt.Errorf("process: 启动 %s: %w", p.OrbdBin, err)
	}
	pr := &orbProc{cmd: cmd, done: make(chan struct{})}
	go func() {
		<-waited
		_ = logf.Close()
		close(pr.done)
	}()
	p.procs[j.OrbID] = pr
	fmt.Fprintf(out, "started pid %d\n", cmd.Process.Pid)
	return result(), nil
}

// prepareSandbox 为沙箱建 link 中继（已有转发到同一目标的中继则沿用），首次启动时记下创建时的网络模式；
// 返回给 orbd 的额外环境变量。
func (p *Process) prepareSandbox(orbID, network, orynURL string) ([]string, error) {
	target, err := relayTarget(orynURL)
	if err != nil {
		return nil, err
	}
	dir := filepath.Join(p.orbDir(orbID), "link")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	sock := filepath.Join(dir, "link.sock")
	if !p.relays.has(orbID, target) {
		if err := p.relays.listen(orbID, sock, 0o600, -1, target); err != nil {
			return nil, err
		}
	}
	for _, name := range []string{"created-network", "network"} {
		f := filepath.Join(p.orbDir(orbID), name)
		if _, err := os.Stat(f); errors.Is(err, fs.ErrNotExist) {
			if err := os.WriteFile(f, []byte(network), 0o644); err != nil {
				return nil, err
			}
		}
	}
	return []string{"ORYN_SANDBOX=1", "ORYN_LINK_VIA=unix:" + sock}, nil
}

// setNetwork 实现 set_network：process 驱动没有真实网络，只改写 network 文件（供测试断言）。
func (p *Process) setNetwork(j Job) error {
	b, err := os.ReadFile(filepath.Join(p.orbDir(j.OrbID), "created-network"))
	if errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("process: orb %s 不是沙箱", j.OrbID)
	}
	if err != nil {
		return err
	}
	if string(b) == "none" && j.Network == "egress" {
		return fmt.Errorf("network_unavailable: sandbox %s was created without a network", j.OrbID)
	}
	return os.WriteFile(filepath.Join(p.orbDir(j.OrbID), "network"), []byte(j.Network), 0o644)
}

// writeTokenFile 原子写入 <home>/.oryn/orb-token（0600）。
func writeTokenFile(home, token string) error {
	dir := filepath.Join(home, ".oryn")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp := filepath.Join(dir, "orb-token.tmp")
	if err := os.WriteFile(tmp, []byte(token), 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, filepath.Join(dir, "orb-token"))
}

func (p *Process) pause(j Job, out io.Writer) error {
	p.mu.Lock()
	pr := p.running(j.OrbID)
	if pr == nil {
		p.mu.Unlock()
		if j.PauseMode == "stop" {
			return nil
		}
		return fmt.Errorf("process: orb %s 未运行", j.OrbID)
	}
	if j.PauseMode == "freeze" {
		defer p.mu.Unlock()
		if pr.frozen {
			return nil
		}
		if err := pr.cmd.Process.Signal(syscall.SIGSTOP); err != nil {
			return err
		}
		pr.frozen = true
		fmt.Fprintln(out, "SIGSTOP")
		return nil
	}
	if pr.frozen {
		_ = pr.cmd.Process.Signal(syscall.SIGCONT)
		pr.frozen = false
	}
	p.mu.Unlock()
	_ = pr.cmd.Process.Signal(syscall.SIGTERM)
	select {
	case <-pr.done:
	case <-time.After(p.StopTimeout):
		_ = pr.cmd.Process.Kill()
		<-pr.done
	}
	fmt.Fprintln(out, "stopped")
	return nil
}

func (p *Process) kill(orbID string) {
	p.mu.Lock()
	pr := p.running(orbID)
	delete(p.procs, orbID)
	p.mu.Unlock()
	if pr == nil {
		return
	}
	_ = pr.cmd.Process.Kill()
	<-pr.done
}

// Close 杀掉全部子进程（测试清理用）。
func (p *Process) Close() {
	p.mu.Lock()
	ids := make([]string, 0, len(p.procs))
	for id := range p.procs {
		ids = append(ids, id)
	}
	p.mu.Unlock()
	for _, id := range ids {
		p.kill(id)
	}
	p.relays.closeAll()
}

// copyTree 递归复制目录（保留权限与符号链接）。
func copyTree(src, dst string) error {
	return filepath.WalkDir(src, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}
		target := filepath.Join(dst, rel)
		info, err := d.Info()
		if err != nil {
			return err
		}
		switch {
		case d.IsDir():
			return os.MkdirAll(target, info.Mode().Perm()|0o700)
		case info.Mode()&fs.ModeSymlink != 0:
			link, err := os.Readlink(path)
			if err != nil {
				return err
			}
			return os.Symlink(link, target)
		case info.Mode().IsRegular():
			return copyFile(path, target, info.Mode().Perm())
		}
		return nil // 跳过 socket / fifo 等
	})
}

func copyFile(src, dst string, mode fs.FileMode) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, mode)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		return err
	}
	return out.Close()
}
