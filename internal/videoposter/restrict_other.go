//go:build !linux

package videoposter

import "github.com/Lynricsy/Oryn/internal/sandbox"

func restrict(_ string, _ []string) error { return sandbox.ErrUnsupported }
