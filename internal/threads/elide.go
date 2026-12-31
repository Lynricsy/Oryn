package threads

import (
	"bytes"
	"encoding/json"
	"slices"
	"strconv"
)

// elideLiveMedia 在广播和缓冲前裁掉音视频、文件原件与媒体 data URL，避免向每个订阅者推送几十 MB。
// 保留来源路径、blob: 引用、图片块；置空的字段按对象累加原字符串字节数（orynElided）供前端占位。
// 没有 data / file_data 或媒体 URL 字段时原样返回（不解析、不分配）；没有命中或 JSON 非法时也原样返回。
// 改写是在原字节上按位置拼接：未命中的部分（数字、键序、转义）逐字节保留，不建中间树。
func elideLiveMedia(line []byte) []byte {
	if !bytes.Contains(line, []byte(`"data"`)) && !bytes.Contains(line, []byte(`_url"`)) && !bytes.Contains(line, []byte(`"file_data"`)) {
		return line
	}
	if !json.Valid(line) {
		return line
	}
	sc := elideScanner{b: line}
	sc.value(sc.ws(0), nil)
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
func (s *elideScanner) value(i int, key []byte) int {
	switch s.b[i] {
	case '{':
		return s.object(i, key)
	case '[':
		i = s.ws(i + 1)
		if s.b[i] == ']' {
			return i + 1
		}
		for {
			i = s.ws(s.value(i, nil))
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
func (s *elideScanner) object(i int, parentKey []byte) int {
	var media bool
	var data [2]int // data 字符串值的区间；data[1]==0 表示没有
	var fields [][2]int
	i = s.ws(i + 1)
	if s.b[i] == '}' {
		return i + 1
	}
	for {
		kEnd := s.str(i)
		key := s.b[i:kEnd]
		vStart := s.ws(s.ws(kEnd) + 1) // 跳过冒号
		vEnd := s.value(vStart, key)
		if s.b[vStart] == '"' {
			raw := s.b[vStart:vEnd]
			switch string(key) {
			case `"type"`:
				switch string(raw) {
				case `"audio"`, `"video"`, `"file"`:
					media = true
				}
			case `"data"`:
				data = [2]int{vStart, vEnd}
			case `"file_data"`:
				if !bytes.HasPrefix(elideContent(raw), []byte("blob:")) {
					fields = append(fields, [2]int{vStart, vEnd})
				}
			default:
				// Chat Completions 的 video_url 等是 {url: ...}，video_read 里则直接是字符串。
				if string(key) == `"url"` {
					key = parentKey
				}
				switch string(key) {
				case `"image_url"`, `"audio_url"`, `"video_url"`, `"file_url"`:
					if bytes.HasPrefix(elideContent(raw), []byte("data:")) {
						fields = append(fields, [2]int{vStart, vEnd})
					}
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
	if (media || string(parentKey) == `"input_audio"`) && data[1] != 0 && !bytes.HasPrefix(elideContent(s.b[data[0]:data[1]]), []byte("blob:")) {
		fields = append(fields, data)
	}
	if len(fields) == 0 {
		return i + 1
	}
	n := 0
	for _, u := range fields {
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
