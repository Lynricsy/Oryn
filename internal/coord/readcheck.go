package coord

import (
	"crypto/sha256"
	"encoding/hex"
	"io"
	"strconv"
)

// 分段续读的校验值（M56）。两次读取之间内容可能变了（线程在改文件，密钥有增删），按原来的位置接着读会悄悄漏掉或重复一段。
// 所以续读标记带上 check=<脱敏后全文的短校验值>；续读时重新取原文、脱敏、计算，对不上就拒绝，不返回任何片段。
//
// 校验值只对脱敏后的内容计算，所以不能用来试探被遮住的值：只有被遮的部分变了、可见文字相同，校验值不变，位置也没有错。

// CodeContentChanged 是续读时内容已与上一段不同。
const CodeContentChanged = "content_changed"

// readCheck 返回脱敏后内容的校验值；各部分带长度，拼接方式不同的内容不会得到同一个值。
func readCheck(parts ...string) string {
	h := sha256.New()
	for _, p := range parts {
		_, _ = io.WriteString(h, strconv.Itoa(len(p))+":")
		_, _ = io.WriteString(h, p)
	}
	return hex.EncodeToString(h.Sum(nil)[:6])
}

// verifyReadCheck 核对续读带来的校验值。错误里不给出现在的值：照着改一下参数接着读，仍然会错位。
func verifyReadCheck(given, current string) error {
	if given == current {
		return nil
	}
	return errf(CodeContentChanged, "内容已变化，请从头重读 (the content is no longer what the earlier part came from, so nothing was returned; start over without offset, column and check)")
}
