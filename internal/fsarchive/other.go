//go:build !linux

package fsarchive

import (
	"context"
	"io"
)

// Serve 见 serve.go。
func Serve(context.Context, io.Reader, io.Writer) error { return ErrUnsupported }

// WriteBaseline 见 baseline.go。
func WriteBaseline(string, string) error { return ErrUnsupported }
