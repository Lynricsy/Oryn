//go:build !linux

package orbdrt

import (
	"errors"
	"net"
)

// sockDiag 在非 Linux 平台上没有 NETLINK_SOCK_DIAG：查询总是报错，调用方退回读 /proc/net/tcp。
type sockDiag struct{}

func (*sockDiag) inode(*net.TCPAddr, net.IP, int) (string, error) {
	return "", errors.ErrUnsupported
}

func (*sockDiag) close() {}
