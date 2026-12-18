package transcript

import (
	"bytes"
	"encoding/json"
)

// WithoutSpotlight 从公开的工具结果和嵌套工具里剔除排名记录。request 会重复首条用户消息、先前的命令等私有上下文。
func WithoutSpotlight(raw json.RawMessage) json.RawMessage {
	if !bytes.Contains(raw, []byte(`"spotlight"`)) && !bytes.Contains(raw, []byte(`\u`)) {
		return raw
	}
	var v any
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	if d.Decode(&v) != nil {
		return nil
	}
	if !stripSpotlight(v) {
		return raw
	}
	return marshalNoEscape(v)
}

func stripSpotlight(v any) bool {
	changed := false
	switch x := v.(type) {
	case map[string]any:
		// 仅去掉形如 Core 跟踪数据的对象，保留工具自身名为 spotlight 的参数和普通结果。
		if trace, ok := x["spotlight"].(map[string]any); ok && (trace["tool"] != nil || trace["request"] != nil || trace["original"] != nil) {
			delete(x, "spotlight")
			changed = true
		}
		for _, value := range x {
			changed = stripSpotlight(value) || changed
		}
	case []any:
		for _, value := range x {
			changed = stripSpotlight(value) || changed
		}
	}
	return changed
}
