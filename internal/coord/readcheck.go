package coord

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"strconv"
	"strings"
)

// 分段读取的续读（M56），read_thread、thread:// 与其它分段给出正文的读工具共用。一段没给全时末尾写
//
//	…[续读：read_thread seq=390 offset=8000 check=1f0c9a2e77b4，还剩 1312 字]
//
// offset 按给模型看的全文（脱敏之后）计数。两次读取之间登记、轮换或删除密钥，或者正文本身被改写，全文就变了，原来的位置
// 会漏字或重复，所以续读要带上 check：对不上就拒绝，让调用方从头重读。

// CodeContentChanged 是续读时正文与读前一段时不同。
const CodeContentChanged = "content_changed"

// readCheck 是正文的校验值；正文由几部分组成时逐个传入（各部分带长度前缀，挪动分界也会变）。parts 必须已经脱敏：校验值会给
// 模型看，拿原文算就能用来猜被遮住的内容。
func readCheck(parts ...string) string {
	h := sha256.New()
	for _, p := range parts {
		_, _ = fmt.Fprintf(h, "%d:", len(p))
		_, _ = io.WriteString(h, p)
	}
	return hex.EncodeToString(h.Sum(nil)[:6])
}

// verifyReadCheck 核对续读带来的校验值 given 与正文现在的校验值 current。错误里不写 current：照抄它就能跳过重读。
func verifyReadCheck(given, current string) error {
	if given == current {
		return nil
	}
	return errf(CodeContentChanged, "the content has changed since you read the earlier part (内容已变化，请从头重读): "+
		"the offset no longer points to the right place, so drop the earlier parts and read again from the beginning, without offset")
}

// needReadCheck 拒绝没带校验值的续读：那样无法发现漏字或重复。取正文之前就能判断。
func needReadCheck(offset int, check string) error {
	if offset <= 0 || check != "" {
		return nil
	}
	return errf(CodeInvalid, "an offset past the beginning needs the check value from the same continuation line; without it, read again from the beginning, without offset")
}

// readRef 写出怎样再读：参数对是 名称、值 相间（toolRef 是工具参数，uriRef 是 thread:// 的查询参数）。
type readRef func(args ...string) string

func toolRef(tool string) readRef {
	return func(args ...string) string {
		var b strings.Builder
		b.WriteString(tool)
		for i := 0; i < len(args); i += 2 {
			b.WriteString(" " + args[i] + "=" + args[i+1])
		}
		return b.String()
	}
}

func uriRef(id string) readRef {
	return func(args ...string) string {
		u, sep := "read thread://"+id, "?"
		for i := 0; i < len(args); i += 2 {
			u, sep = u+sep+args[i]+"="+args[i+1], "&"
		}
		return u
	}
}

// continueLine 是续读标记（带换行），调用方把它写在不可信正文之后：全文共 total 字，下一段从 end 起，check 是全文的校验值，args 是指明在读什么的参数对
// （如 "seq", "390"）。已经给全时为空。
func continueLine(ref readRef, end, total int, check string, args ...string) string {
	if end >= total {
		return ""
	}
	args = append(args[:len(args):len(args)], "offset", strconv.Itoa(end), "check", check)
	return fmt.Sprintf("…[续读：%s，还剩 %d 字]\n", ref(args...), total-end)
}
