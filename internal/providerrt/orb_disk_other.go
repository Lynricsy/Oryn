//go:build !unix

package providerrt

import (
	"context"
	"errors"
	"os"
)

func allocatedFileBytes(info os.FileInfo) int64 {
	return info.Size()
}

// physicalTreeBytes 依赖 openat/fstatat，非 unix 平台不支持（Docker 驱动只在 Linux 上运行）。
func physicalTreeBytes(context.Context, string) (int64, bool, error) {
	return 0, false, errors.ErrUnsupported
}
