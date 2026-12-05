//go:build linux

package orbdrt

import (
	"encoding/binary"
	"errors"
	"fmt"
	"net"
	"strconv"
	"sync"
	"syscall"
	"time"
)

// sockDiag 是复用的 NETLINK_SOCK_DIAG 套接字，按四元组精确查询客户端 socket 的 inode（不读 /proc/net/tcp 全表）。
// 不每次新建套接字：一批连接同时到达时，各自阻塞在系统调用里的查找会让 Go 运行时临时加开线程，这一轮查找要等
// 数毫秒（S3 真机探针实测约 9ms）；复用一个套接字、在互斥锁下串行查询（每次约 10µs）没有这个问题。
type sockDiag struct {
	mu   sync.Mutex
	fd   int
	open bool
	seq  uint32
	buf  [8192]byte // 应答缓冲（mu 保护）
}

// sockDiagTimeout 是等一次 sock_diag 应答的上限；超时的查询退回读 /proc/net/tcp。
const sockDiagTimeout = time.Second

// inode 查 remote → dst:dstPort 这条 TCP 连接的客户端 socket inode；没有这条连接时为空串。只处理 IPv4。
// 出错（含超时）时关掉套接字，下次重建，不会读到迟到的应答。
func (s *sockDiag) inode(remote *net.TCPAddr, dst net.IP, dstPort int) (string, error) {
	src, dst4 := remote.IP.To4(), dst.To4()
	if src == nil || dst4 == nil {
		return "", errors.New("sock_diag: IPv4 only")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.open {
		fd, err := syscall.Socket(syscall.AF_NETLINK, syscall.SOCK_RAW|syscall.SOCK_CLOEXEC, 4 /* NETLINK_SOCK_DIAG */)
		if err != nil {
			return "", err
		}
		tv := syscall.NsecToTimeval(sockDiagTimeout.Nanoseconds())
		if err := syscall.SetsockoptTimeval(fd, syscall.SOL_SOCKET, syscall.SO_RCVTIMEO, &tv); err != nil {
			_ = syscall.Close(fd)
			return "", err
		}
		s.fd, s.open = fd, true
	}
	s.seq++
	ino, err := s.query(src, dst4, remote.Port, dstPort)
	if err != nil {
		_ = syscall.Close(s.fd)
		s.open = false
	}
	return ino, err
}

func (s *sockDiag) close() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.open {
		_ = syscall.Close(s.fd)
		s.open = false
	}
}

func (s *sockDiag) query(src, dst net.IP, srcPort, dstPort int) (string, error) {
	const (
		sockDiagByFamily = 20
		nlmsgError       = 2
	)
	// nlmsghdr(16) + inet_diag_req_v2(56)
	req := make([]byte, 16+56)
	binary.LittleEndian.PutUint32(req[0:], uint32(len(req)))
	binary.LittleEndian.PutUint16(req[4:], sockDiagByFamily)
	binary.LittleEndian.PutUint16(req[6:], syscall.NLM_F_REQUEST)
	binary.LittleEndian.PutUint32(req[8:], s.seq)
	b := req[16:]
	b[0], b[1] = syscall.AF_INET, syscall.IPPROTO_TCP
	binary.LittleEndian.PutUint32(b[4:], 0xffffffff) // 所有状态
	id := b[8:]                                      // inet_diag_sockid
	binary.BigEndian.PutUint16(id[0:], uint16(srcPort))
	binary.BigEndian.PutUint16(id[2:], uint16(dstPort))
	copy(id[4:8], src)
	copy(id[20:24], dst)
	binary.LittleEndian.PutUint32(id[40:], 0xffffffff) // INET_DIAG_NOCOOKIE
	binary.LittleEndian.PutUint32(id[44:], 0xffffffff)
	if err := syscall.Sendto(s.fd, req, 0, &syscall.SockaddrNetlink{Family: syscall.AF_NETLINK}); err != nil {
		return "", err
	}
	for {
		n, _, err := syscall.Recvfrom(s.fd, s.buf[:], 0)
		if err == syscall.EINTR {
			continue
		}
		// 出错（含 SO_RCVTIMEO 超时）时 n 为 -1：先判错误与长度，再切片
		if err != nil {
			return "", err
		}
		if n < 16 {
			return "", errors.New("sock_diag: short reply")
		}
		buf := s.buf[:n]
		if binary.LittleEndian.Uint32(buf[8:]) != s.seq {
			continue // 不是这次查询的应答
		}
		switch binary.LittleEndian.Uint16(buf[4:]) {
		case nlmsgError:
			if n >= 20 && int32(binary.LittleEndian.Uint32(buf[16:])) == -int32(syscall.ENOENT) {
				return "", nil
			}
			return "", errors.New("sock_diag: error reply")
		case sockDiagByFamily:
			// inet_diag_msg：family state timer retrans(4) + id(48) + expires rqueue wqueue uid(16) + inode
			if n < 16+72 {
				return "", errors.New("sock_diag: short reply")
			}
			return strconv.FormatUint(uint64(binary.LittleEndian.Uint32(buf[16+68:])), 10), nil
		}
		return "", fmt.Errorf("sock_diag: unexpected reply type %d", binary.LittleEndian.Uint16(buf[4:]))
	}
}
