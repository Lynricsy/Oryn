// Package fault 把没有归类的内部错误变成能给用户看的答复。原文（数据库报错、文件路径）只进日志，不写进响应。
package fault

import (
	"errors"
	"net/http"
	"syscall"

	"github.com/Lynricsy/Oryn/internal/store"
)

const (
	// CodeBusy：暂时故障（数据库被占用、读库超时），稍后重试可能成功。
	CodeBusy = "temporarily_unavailable"
	// CodeDiskFull：控制面的数据盘写满，清理之前重试也没有用。
	CodeDiskFull = "server_disk_full"
	// CodeInternal：其余内部错误。
	CodeInternal = "internal"
)

// Public 返回 err 对外的 HTTP 状态、错误码与说明。调用方负责把 err 记进日志。
func Public(err error) (status int, code, message string) {
	switch {
	case store.Full(err), errors.Is(err, syscall.ENOSPC):
		return http.StatusInsufficientStorage, CodeDiskFull, "服务器的磁盘满了，请清理后重试"
	case store.Busy(err):
		return http.StatusServiceUnavailable, CodeBusy, "服务器暂时忙，请稍后重试"
	default:
		return http.StatusInternalServerError, CodeInternal, "服务器出错了，请稍后重试"
	}
}
