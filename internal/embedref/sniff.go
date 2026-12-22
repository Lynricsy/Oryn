package embedref

import (
	"bytes"
	"net/http"
	"strings"
)

// SniffBytes 是 MatchesContent 需要的文件头长度。
const SniffBytes = 512

// MatchesContent 判断文件头是否像 mime 说的媒体（mime 取自扩展名）。同一类里容器或编码不同（扩展名写 .png 实为 JPEG、
// .mp4 实为 mov）也算符合：浏览器按内容解码。mime 不在媒体白名单里时为 false。
func MatchesContent(mime string, head []byte) bool {
	kind, ok := KindOfMIME(mime)
	if !ok {
		return false
	}
	brand := ""
	if len(head) >= 12 && string(head[4:8]) == "ftyp" {
		brand = string(head[8:12])
	}
	avif := brand == "avif" || brand == "avis"
	sniffed := http.DetectContentType(head)
	switch kind {
	case Image:
		if mime == "image/svg+xml" {
			return strings.HasPrefix(sniffed, "text/") && bytes.Contains(bytes.ToLower(head), []byte("<svg"))
		}
		return avif || strings.HasPrefix(sniffed, "image/")
	case Video, Audio:
		if brand != "" {
			return !avif
		}
		switch {
		case bytes.HasPrefix(head, []byte("\x1a\x45\xdf\xa3")), // webm / mkv
			bytes.HasPrefix(head, []byte("OggS")):
			return true
		case kind == Video:
			// 老的 mov 没有 ftyp，第一个 atom 直接是这几种
			return len(head) >= 8 && (string(head[4:8]) == "moov" || string(head[4:8]) == "mdat" || string(head[4:8]) == "wide")
		}
		return sniffed == "audio/wave" || bytes.HasPrefix(head, []byte("fLaC")) || bytes.HasPrefix(head, []byte("ID3")) ||
			bytes.HasPrefix(head, []byte("ADIF")) ||
			len(head) >= 2 && head[0] == 0xff && head[1]&0xe0 == 0xe0 // MPEG 音频与 ADTS 的帧同步字
	}
	return false
}
