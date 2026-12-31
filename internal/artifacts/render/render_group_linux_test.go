package render

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestRenderWaitDelayIsNotSuccess(t *testing.T) {
	dir := t.TempDir()
	exe := filepath.Join(dir, "render")
	require.NoError(t, os.WriteFile(exe, []byte("#!/bin/sh\nsleep 10 & echo partial\n"), 0o755))
	r := &Renderer{cfg: Config{Exe: exe}}
	err := r.exec(t.Context(), chromiumJob{Dir: dir, DumpDOM: true}, 2*waitDelay, &capBuffer{limit: maxDOM})
	require.ErrorContains(t, err, exec.ErrWaitDelay.Error())
}

// 主进程先退，子进程保留输出管道。排空期间必须仍持有组号；取消不能等满 WaitDelay。
func TestRenderGroupLifetime(t *testing.T) {
	dir := t.TempDir()
	exe := filepath.Join(dir, "render")
	require.NoError(t, os.WriteFile(exe, []byte(`#!/bin/sh
echo $$ >leader
(exec 3<gate; echo ready >ready; exec cat <&3) &
echo $! >child
`), 0o755))
	r := &Renderer{cfg: Config{Exe: exe}}
	for _, mode := range []string{"cancel", "timeout", "normal"} {
		t.Run(mode, func(t *testing.T) {
			t.Parallel()
			job := chromiumJob{Dir: t.TempDir(), DumpDOM: true}
			gate := filepath.Join(job.Dir, "gate")
			require.NoError(t, syscall.Mkfifo(gate, 0600))
			fd, err := os.OpenFile(gate, os.O_RDWR, 0)
			require.NoError(t, err)
			defer fd.Close()
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			timeout := 10 * time.Second
			if mode == "timeout" {
				timeout = time.Second
			}
			out := &capBuffer{limit: maxDOM}
			done := make(chan error, 1)
			go func() { done <- r.exec(ctx, job, timeout, out) }()
			state := func(name string) string {
				b, _ := os.ReadFile(filepath.Join(job.Dir, name))
				pid, err := strconv.Atoi(strings.TrimSpace(string(b)))
				if err != nil {
					return ""
				}
				stat, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
				if errors.Is(err, os.ErrNotExist) {
					return "gone"
				}
				if err != nil {
					return ""
				}
				return strings.Fields(string(stat[strings.LastIndexByte(string(stat), ')')+1:]))[0]
			}
			// 子进程已打开 FIFO 后才允许关闭写端。
			require.Eventually(t, func() bool {
				_, err := os.Stat(filepath.Join(job.Dir, "ready"))
				s := state("leader")
				return err == nil && (s == "Z" || s == "gone")
			}, time.Second, time.Millisecond)
			if s := state("leader"); s != "Z" {
				t.Errorf("输出排空前已释放组号：%s", s)
			}
			start := time.Now()
			switch mode {
			case "cancel":
				cancel()
			case "normal":
				_, err = fd.WriteString("last line\n")
				require.NoError(t, err)
				require.NoError(t, fd.Close())
			}
			select {
			case err = <-done:
			case <-time.After(2 * time.Second):
				t.Fatal("渲染未及时结束")
			}
			switch mode {
			case "cancel":
				require.ErrorIs(t, err, context.Canceled)
				require.Less(t, time.Since(start), time.Second)
			case "timeout":
				require.ErrorContains(t, err, "超过 1s")
			case "normal":
				require.NoError(t, err)
				require.Equal(t, "last line\n", string(out.buf))
			}
			require.Eventually(t, func() bool { s := state("child"); return s == "gone" || s == "Z" }, time.Second, time.Millisecond)
		})
	}
}
