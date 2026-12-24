//go:build linux

package fsarchive

import (
	"bytes"
	"os"
	"strconv"
	"time"

	"golang.org/x/sys/unix"
)

// 保存期间 orb 里不该有 orbd 以外的程序在跑（控制面只唤醒、不启动服务，见 internal/orbs/hold.go），但拦不住别的途径起来的
// 进程。把它们暂停住，保存的就是同一时刻的内容（数据库的主文件与 WAL 因此总是配套的），从保存完到删除环境之间也没有东西
// 再写。之后改变主意时由 thaw 恢复。

type proc struct {
	pid, ppid int
	state     byte
}

// processes 列出用户态进程（不含内核线程）。
func processes() []proc {
	des, _ := os.ReadDir("/proc")
	var out []proc
	for _, de := range des {
		pid, err := strconv.Atoi(de.Name())
		if err != nil {
			continue
		}
		b, err := os.ReadFile("/proc/" + de.Name() + "/stat")
		if err != nil {
			continue
		}
		// pid (comm) state ppid …；comm 里可以有空格与括号
		i := bytes.LastIndexByte(b, ')')
		if i < 0 {
			continue
		}
		f := bytes.Fields(b[i+1:])
		if len(f) < 2 || len(f[0]) != 1 {
			continue
		}
		ppid, _ := strconv.Atoi(string(f[1]))
		if pid == 2 || ppid == 2 || f[0][0] == 'Z' {
			continue
		}
		out = append(out, proc{pid: pid, ppid: ppid, state: f[0][0]})
	}
	return out
}

// foreign 返回 orbd、本进程以及两者的祖先之外的进程。
func foreign(orbd int) []proc {
	ps := processes()
	parent := map[int]int{}
	for _, p := range ps {
		parent[p.pid] = p.ppid
	}
	keep := map[int]bool{1: true}
	for _, pid := range []int{orbd, os.Getpid()} {
		for ; pid > 1 && !keep[pid]; pid = parent[pid] {
			keep[pid] = true
		}
	}
	out := ps[:0]
	for _, p := range ps {
		if !keep[p.pid] {
			out = append(out, p)
		}
	}
	return out
}

// freeze 暂停 foreign 进程，直到没有还在跑的（期间可能又派生了新的）。停不下来的（不可中断的 I/O）由保存后的比对兜住。
func freeze(orbd int) {
	for range 50 {
		running := false
		for _, p := range foreign(orbd) {
			if p.state != 'T' && p.state != 't' {
				running = true
				_ = unix.Kill(p.pid, unix.SIGSTOP)
			}
		}
		if !running {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func thaw(orbd int) {
	for _, p := range foreign(orbd) {
		if p.state == 'T' {
			_ = unix.Kill(p.pid, unix.SIGCONT)
		}
	}
}
