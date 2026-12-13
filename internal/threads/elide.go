package threads

import (
	"bytes"
	"encoding/json"
	"slices"
	"strconv"
)

// 实时帧里的大块媒体数据（音频块的 base64、video_read 结果里的 data URL）对浏览器没有用：omp 落盘时把它们
// 外置成 blob:sha256 引用，入库后的条目会替换在途帧。原样广播只会把几十 MB 推给每个订阅者并留在实时缓冲里，
// 所以在帧进入实时缓冲与广播之前把它们裁掉，只留原字节数（orynElided）供前端显示占位。

var (
	elideAudioMark = []byte(`"type":"audio"`)
	elideURLMark   = []byte(`_url":"data:`)
)

// elideLiveMedia 递归改写一条实时事件帧：
//   - `"type":"audio"` 且 data 为非 blob: 字符串的对象：data 置空，加 orynElided=原字符串字节数；
//   - 键 image_url / audio_url 的值为 data: 字符串：值置空，同一对象的 orynElided 累加原字节数。
//
// 其它内容（含图片块）不动。帧里没有这两种特征时原样返回（不解析、不分配）；没有命中或 JSON 非法时也原样返回。
// 改写是在原字节上按位置拼接：未命中的部分（数字、键序、转义）逐字节保留，不建中间树。
func elideLiveMedia(line []byte) []byte {
	if !bytes.Contains(line, elideAudioMark) && !bytes.Contains(line, elideURLMark) {
		return line
	}
	if !json.Valid(line) {
		return line
	}
	sc := elideScanner{b: line}
	sc.value(sc.ws(0))
	if len(sc.edits) == 0 {
		return line
	}
	// 外层对象的置空可能位于内层对象之前，按位置排序后拼接（各编辑区间互不重叠）
	slices.SortFunc(sc.edits, func(a, b elideEdit) int { return a.from - b.from })
	out := make([]byte, 0, len(line)-sc.removed+len(sc.edits)*24)
	at := 0
	for _, e := range sc.edits {
		out = append(out, line[at:e.from]...)
		if e.insert >= 0 {
			out = append(out, `,"orynElided":`...)
			out = strconv.AppendInt(out, int64(e.insert), 10)
		} else {
			out = append(out, `""`...)
		}
		at = e.to
	}
	return append(out, line[at:]...)
}

// elideEdit 是一处改写：insert<0 时把 [from,to) 的字符串值换成 ""；否则在 from（对象的右花括号前）插入 orynElided=insert。
type elideEdit struct {
	from, to int
	insert   int
}

// elideScanner 在已校验合法的 JSON 上做递归下降，只记录改写位置。
type elideScanner struct {
	b       []byte
	edits   []elideEdit
	removed int // 被置空的字符串总字节数，用于预估输出容量
}

func (s *elideScanner) ws(i int) int {
	for i < len(s.b) {
		switch s.b[i] {
		case ' ', '\t', '\n', '\r':
			i++
		default:
			return i
		}
	}
	return i
}

// value 扫过从 i 开始的一个值，返回其后的位置。
func (s *elideScanner) value(i int) int {
	switch s.b[i] {
	case '{':
		return s.object(i)
	case '[':
		i = s.ws(i + 1)
		if s.b[i] == ']' {
			return i + 1
		}
		for {
			i = s.ws(s.value(i))
			if s.b[i] == ']' {
				return i + 1
			}
			i = s.ws(i + 1) // 跳过逗号
		}
	case '"':
		return s.str(i)
	}
	for i < len(s.b) { // 数字与 true/false/null
		switch s.b[i] {
		case ',', '}', ']', ' ', '\t', '\n', '\r':
			return i
		}
		i++
	}
	return i
}

// str 扫过从 i（左引号）开始的字符串，返回右引号之后的位置。
func (s *elideScanner) str(i int) int {
	for i++; ; i++ {
		switch s.b[i] {
		case '\\':
			i++
		case '"':
			return i + 1
		}
	}
}

// object 扫过从 i（左花括号）开始的对象，记录本对象的改写，返回右花括号之后的位置。
func (s *elideScanner) object(i int) int {
	var audio bool
	var data [2]int // data 字符串值的区间；data[1]==0 表示没有
	var urls [][2]int
	i = s.ws(i + 1)
	if s.b[i] == '}' {
		return i + 1
	}
	for {
		kEnd := s.str(i)
		key := s.b[i:kEnd]
		vStart := s.ws(s.ws(kEnd) + 1) // 跳过冒号
		vEnd := s.value(vStart)
		if s.b[vStart] == '"' {
			switch string(key) {
			case `"type"`:
				audio = string(s.b[vStart:vEnd]) == `"audio"`
			case `"data"`:
				data = [2]int{vStart, vEnd}
			case `"image_url"`, `"audio_url"`:
				if bytes.HasPrefix(elideContent(s.b[vStart:vEnd]), []byte("data:")) {
					urls = append(urls, [2]int{vStart, vEnd})
				}
			}
		} else if string(key) == `"data"` {
			data = [2]int{}
		}
		i = s.ws(vEnd)
		if s.b[i] == '}' {
			break
		}
		i = s.ws(i + 1) // 跳过逗号
	}
	if audio && data[1] != 0 && !bytes.HasPrefix(elideContent(s.b[data[0]:data[1]]), []byte("blob:")) {
		urls = append(urls, data)
	}
	if len(urls) == 0 {
		return i + 1
	}
	n := 0
	for _, u := range urls {
		n += len(elideContent(s.b[u[0]:u[1]]))
		s.removed += u[1] - u[0]
		s.edits = append(s.edits, elideEdit{from: u[0], to: u[1], insert: -1})
	}
	s.edits = append(s.edits, elideEdit{from: i, to: i, insert: n})
	return i + 1
}

// elideContent 返回 JSON 字符串字面量解码后的内容；没有转义时直接切原字节，不分配。
func elideContent(raw []byte) []byte {
	if bytes.IndexByte(raw, '\\') < 0 {
		return raw[1 : len(raw)-1]
	}
	var v string
	_ = json.Unmarshal(raw, &v)
	return []byte(v)
}
