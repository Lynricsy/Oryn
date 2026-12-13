package payments

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/childproc"
)

type binary struct {
	path, home string
	installMu  sync.Mutex
	mtime      time.Time
	status     apigen.PaymentsBinary
}

func newBinary(path, home, rel string) binary {
	managed := path == ""
	if managed {
		path = filepath.Join(home, rel)
	}
	return binary{path: path, home: home, status: apigen.PaymentsBinary{Managed: managed}}
}

func (b *binary) installed() bool { return b.status.Path != nil }

// command 不继承控制面的密钥、代理与 npm 配置。取消时连同 npm 等启动的子进程一起结束。
func (b *binary) command(ctx context.Context, name string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Dir = b.home
	cmd.Env = []string{"HOME=" + b.home, "PATH=" + os.Getenv("PATH"), "LANG=C.UTF-8", "LINK_CLI_SKIP_SKILL_INSTALL=1", "NO_UPDATE_NOTIFIER=1"}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	cmd.WaitDelay = 2 * time.Second
	return cmd
}

// probe 在 Service.mu 下调用。安装中不发布磁盘上的半成品。
func (b *binary) probe(ctx context.Context) {
	if b.status.Install != nil && b.status.Install.State == apigen.PaymentsInstallRunning {
		return
	}
	b.probeVersion(ctx)
}

func (b *binary) probeVersion(ctx context.Context) {
	info, err := os.Stat(b.path)
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0o111 == 0 {
		b.status.Path, b.status.Version = nil, nil
		b.mtime = time.Time{}
		return
	}
	if b.mtime.Equal(info.ModTime()) && b.installed() {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	cmd := b.command(ctx, b.path, "--version")
	out := tail{limit: 512}
	cmd.Stdout, cmd.Stderr = &out, &out
	b.status.Path, b.status.Version = new(b.path), nil
	if cmd.Run() == nil {
		if v := strings.TrimSpace(string(out.buf)); v != "" {
			b.status.Version = &v
		}
	}
	b.mtime = info.ModTime()
}

// InstallAlipay 启动支付宝官方安装器。
func (s *Service) InstallAlipay(ctx context.Context) error {
	return s.install(ctx, &s.alipay, "npx", "-y", "@alipay/agent-payment@1.0.34", "install-cli")
}

// InstallLink 把指定版本安装到独立前缀，不改系统 npm 的全局目录。
func (s *Service) InstallLink(ctx context.Context) error {
	return s.install(ctx, &s.link, "npm", "install", "-g", "--prefix", filepath.Join(s.cfg.LinkDir, "npm"), "@stripe/link-cli@1.7.1", "--no-audit", "--no-fund")
}

func (s *Service) install(ctx context.Context, b *binary, name string, args ...string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if !b.installMu.TryLock() {
		return conflict("install_busy", "已有进行中的安装")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if !b.status.Managed {
		b.installMu.Unlock()
		return conflict("path_configured", "已在 orynd.yaml 指定 CLI 路径")
	}
	if err := s.ctx.Err(); err != nil {
		b.installMu.Unlock()
		return err
	}
	job := apigen.PaymentsInstallJob{StartedAt: time.Now().UnixMilli(), State: apigen.PaymentsInstallRunning}
	b.status.Install = &job
	s.wg.Go(func() {
		ctx, cancel := context.WithTimeout(s.ctx, 10*time.Minute)
		defer cancel()
		cmd := b.command(ctx, name, args...)
		out := tail{limit: 2048}
		cmd.Stdout, cmd.Stderr = &out, &out
		wait, err := childproc.Start(cmd)
		if err == nil {
			err = <-wait
		}
		if ctx.Err() != nil {
			err = ctx.Err()
		}
		if b == &s.link {
			s.authMu.Lock()
		}
		s.mu.Lock()
		b.mtime = time.Time{}
		b.probeVersion(s.ctx)
		if b == &s.link {
			installed := b.installed()
			s.mu.Unlock()
			account := s.readAccount(s.ctx, installed)
			s.mu.Lock()
			s.account = account
			if account.State == apigen.PaymentsLinkSignedIn {
				s.clearLoginLocked()
			}
		}
		done := job
		done.State = apigen.PaymentsInstallDone
		if err == nil && (!b.installed() || b.status.Version == nil) {
			err = fmt.Errorf("安装后无法获取 %s 版本", filepath.Base(b.path))
		}
		if err != nil {
			done.State, done.Error = apigen.PaymentsInstallFailed, new(out.reason(err))
		} else {
			done.Version = b.status.Version
		}
		done.FinishedAt = new(time.Now().UnixMilli())
		b.status.Install = &done
		if b == &s.link && err == nil {
			s.server.stop()
		}
		s.mu.Unlock()
		if b == &s.link {
			s.authMu.Unlock()
		}
		b.installMu.Unlock()
		s.Refresh()
	})
	return nil
}

// tail 用于同一 cmd 的 stdout/stderr（os/exec 串行写，Wait 后才读取）。
type tail struct {
	limit int
	buf   []byte
}

func (w *tail) Write(p []byte) (int, error) {
	n := len(p)
	if n >= w.limit {
		w.buf = append(w.buf[:0], p[n-w.limit:]...)
	} else {
		if over := len(w.buf) + n - w.limit; over > 0 {
			w.buf = w.buf[:copy(w.buf, w.buf[over:])]
		}
		w.buf = append(w.buf, p...)
	}
	return n, nil
}

func (w *tail) reason(err error) string {
	return strings.TrimSpace(err.Error() + "\n" + string(w.buf))
}
