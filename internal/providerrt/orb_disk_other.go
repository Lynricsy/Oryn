//go:build !unix

package providerrt

import "os"

func allocatedFileBytes(info os.FileInfo) int64 {
	return info.Size()
}

type fileKey struct{}

func hardLinkKey(os.FileInfo) (fileKey, bool) { return fileKey{}, false }
