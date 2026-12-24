//go:build !linux

package fsarchive

import (
	"context"
	"io"
)

// Serve 见 serve.go。
func Serve(context.Context, io.Reader, io.Writer) error { return ErrUnsupported }

// CheckRoom 见 room.go；只有 Linux 的 orb 有工作区归档。
func CheckRoom(string, Need, int64) error { return nil }

// WriteBaseline 见 baseline.go。
func WriteBaseline(string, string) error { return ErrUnsupported }
