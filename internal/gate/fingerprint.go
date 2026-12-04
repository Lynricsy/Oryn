package gate

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
)

// Fingerprint 是一次动作的精确指纹：sha256(bot_id NUL surface NUL target NUL 规范化参数) 的十六进制，
// 只用于重试放行、坚持重提与被拒冷却的判定（不做「始终允许」）。各段都不含 NUL，不会串段；
// 规范化参数 = 递归按键排序、无多余空白的 JSON，数字保持原文；参数为空当 `{}`。参数不是合法 JSON 返回错误。
func Fingerprint(botID string, surface Surface, target string, args json.RawMessage) (string, error) {
	canon, err := canonicalJSON(args)
	if err != nil {
		return "", err
	}
	h := sha256.New()
	for i, part := range [][]byte{[]byte(botID), []byte(surface), []byte(target), canon} {
		if i > 0 {
			h.Write([]byte{0})
		}
		h.Write(part)
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// canonicalJSON 返回 raw 的规范形式：对象键按字典序（encoding/json 编码 map 时排序）、无空白、数字原样（json.Number）。
func canonicalJSON(raw json.RawMessage) ([]byte, error) {
	if len(bytes.TrimSpace(raw)) == 0 {
		return []byte(`{}`), nil
	}
	v, err := decodeArgs(raw)
	if err != nil {
		return nil, err
	}
	return marshal(v)
}

// decodeArgs 解码参数（数字保持 json.Number）；空输入为 nil，不是单个合法 JSON 值返回错误。
func decodeArgs(raw json.RawMessage) (any, error) {
	if len(bytes.TrimSpace(raw)) == 0 {
		return nil, nil
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return nil, fmt.Errorf("gate: arguments are not valid JSON: %w", err)
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return nil, errors.New("gate: arguments have trailing data after the JSON value")
	}
	return v, nil
}
