package transcript

import (
	"encoding/base64"
	"encoding/binary"
)

// forUser 报告思考块其实是写给用户的话：Core 标了 narration 或 progressUpdate（工具调用之间的进度说明），或者没带标记但签名写明
// 是 narration。短标题（titles）不算。与 Web 的 thinking-presentation.ts 同一套规则。
func (b block) forUser() bool {
	return b.Progress || (!b.Titles && (b.Narration || narrationSignature(b.Signature)))
}

// 头在签名最前面，只解码这么多字符（须是 4 的倍数）；整个签名可达上万字符。
const signaturePrefix = 512

// narrationSignature 读 Anthropic 思考块签名开头的明文：base64 的 protobuf，外层字段 2 是信封，信封字段 1 是头，头的字段 8 写明
// 块类型（`thinking` 是推理，`narration` 是写给用户的话）。别家的签名、读不懂的签名都算否。同 Web 的 lib/anthropic-signature.ts。
func narrationSignature(sig string) bool {
	if len(sig) > signaturePrefix {
		sig = sig[:signaturePrefix]
	}
	raw, err := base64.StdEncoding.DecodeString(sig)
	if err != nil {
		return false
	}
	// 只解码了开头，信封总会被截断
	return string(protoField(protoField(protoField(raw, 2, true), 1, false), 8, false)) == "narration"
}

// protoField 取第一个指定的长度前缀字段；读不懂，或内容不足声明的长度时返回 nil。clipped 允许内容不完整。
func protoField(b []byte, field uint64, clipped bool) []byte {
	for len(b) > 0 {
		tag, n := binary.Uvarint(b)
		if n <= 0 {
			return nil
		}
		b = b[n:]
		var size uint64
		switch tag & 7 {
		case 0:
			if _, n = binary.Uvarint(b); n <= 0 {
				return nil
			}
			size = uint64(n)
		case 1:
			size = 8
		case 2:
			if size, n = binary.Uvarint(b); n <= 0 {
				return nil
			}
			b = b[n:]
			if tag>>3 == field {
				if size <= uint64(len(b)) {
					return b[:size]
				}
				if clipped {
					return b
				}
				return nil
			}
		case 5:
			size = 4
		default:
			return nil
		}
		if size > uint64(len(b)) {
			return nil
		}
		b = b[size:]
	}
	return nil
}
