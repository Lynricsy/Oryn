//go:build linux

package main

import (
	"errors"
	"fmt"
	"io"
	"os"
)

// 这个字段写入冷备清单，不依赖恢复当时的版本目录或待执行计划。
// 旧盘副本始终不动；换下的盘和原件仍留在各自文件系统上。
type rootRecovery struct {
	Live, Next, Saved    string
	OldSHA256, NewSHA256 string
}

type inspectedRoot struct{ live, prior evidence }

// 整份人工恢复必须重新验内容：发生过原子交换或重启后，不能再用升级前的身份。
func (r *rootRecovery) inspect() (*inspectedRoot, error) {
	if r == nil {
		return nil, nil
	}
	if !validSHA(r.OldSHA256) || !validSHA(r.NewSHA256) || r.OldSHA256 == r.NewSHA256 {
		return nil, errors.New("无效的根盘恢复摘要")
	}
	var out inspectedRoot
	for _, item := range []struct {
		path   string
		target *evidence
	}{{r.Live, &out.live}, {r.Next, &out.prior}, {r.Saved, nil}} {
		e, err := measure(item.path, func(w io.Writer, f *os.File) (int64, error) { return io.Copy(w, f) })
		if err != nil {
			return nil, err
		}
		if item.target != nil {
			*item.target = e
		} else if e.SHA256 != r.OldSHA256 {
			return nil, fmt.Errorf("根盘备份与批准版本不符：%s", item.path)
		}
	}
	if out.live.SHA256 == r.OldSHA256 && out.prior.SHA256 == r.NewSHA256 {
		return nil, nil
	}
	if out.live.SHA256 != r.NewSHA256 || out.prior.SHA256 != r.OldSHA256 {
		return nil, errors.New("根盘不是此次交换的完整一对，保留现场")
	}
	return &out, nil
}

func (s *inspectedRoot) exchange() error {
	if err := s.live.check(); err != nil {
		return err
	}
	if err := s.prior.check(); err != nil {
		return err
	}
	f := exchange{Live: s.live.Path, Next: s.prior.Path}
	if err := swapPaths(f.Live, f.Next); err != nil {
		return err
	}
	return syncSwap(f)
}
