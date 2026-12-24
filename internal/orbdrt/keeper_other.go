//go:build !linux

package orbdrt

import "github.com/Lynricsy/Oryn/internal/fsarchive"

// StartKeeper 见 keeper_linux.go。
func StartKeeper() error { return fsarchive.ErrUnsupported }

// KeeperTakeOver 见 keeper_linux.go。
func KeeperTakeOver() {}
