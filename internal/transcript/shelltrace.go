package transcript

import "bytes"

// omp 的 bash 结果带着整份执行轨迹（details.trace，见 Core 的 ShellTrace：头一个键总是 v），常是输出文字的几十倍，只有终端界面
// 用得上；Oryn 的卡片用环境里预先渲染好的 details.orynPseudo。
var shellTraceMark = []byte(`"trace":{"v":`)

// WithoutTrace 从发给客户端的 JSON 里剪掉执行轨迹，其余逐字节保留；没有轨迹时原样返回，不分配。
// 特征里的引号没有转义，不会命中字符串里的文字。
func WithoutTrace(raw []byte) []byte {
	from := bytes.Index(raw, shellTraceMark)
	if from < 0 {
		return raw
	}
	out := make([]byte, 0, from+1024)
	at := 0
	for from >= 0 {
		start := at + from
		end := objectEnd(raw, start+len(`"trace":`))
		if end < 0 {
			return raw // 不完整的 JSON
		}
		if start > 0 && raw[start-1] == ',' {
			start--
		} else if end < len(raw) && raw[end] == ',' {
			end++
		}
		out = append(out, raw[at:start]...)
		at = end
		from = bytes.Index(raw[at:], shellTraceMark)
	}
	return append(out, raw[at:]...)
}

// objectEnd 返回从 i 处 `{` 开始的对象之后的位置；没有闭合时为 -1。
func objectEnd(b []byte, i int) int {
	depth := 0
	for ; i < len(b); i++ {
		switch b[i] {
		case '"':
			for i++; i < len(b) && b[i] != '"'; i++ {
				if b[i] == '\\' {
					i++
				}
			}
		case '{':
			depth++
		case '}':
			if depth--; depth == 0 {
				return i + 1
			}
		}
	}
	return -1
}
