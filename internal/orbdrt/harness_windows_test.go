package orbdrt

import "testing"

// setupFakedesk：桌面只在 orb（Linux）上有，Windows 上不建假桌面。
func setupFakedesk(string) error { return nil }

// mkfifo：Windows 没有 FIFO，用到它的测试跳过。
func mkfifo(t *testing.T, _ string, _ uint32) error {
	t.Skip("FIFOs are not available on Windows")
	return nil
}
