//go:build !linux

package orbdrt

import (
	"github.com/Lynricsy/Oryn/internal/sandbox"
	"io/fs"
)

func coordStamp(fs.FileInfo) coordFileStamp { return coordFileStamp{} }
func coordMultiLink(fs.FileInfo) bool       { return true }
func coordFileIdle(string, bool) error      { return sandbox.ErrUnsupported }
