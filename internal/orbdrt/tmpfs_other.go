//go:build !linux

package orbdrt

func tmpfsUsage(string) (used, limit uint64, ok bool) { return 0, 0, false }
