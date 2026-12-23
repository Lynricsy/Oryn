//go:build !linux

package providerrt

import "errors"

const tmpfsResizable = false

func setTmpfsSize(string, int64) error { return errors.ErrUnsupported }
