package api

import (
	"bytes"
	"encoding/json"
	"io"
	"maps"
	"net/http"
	"slices"
)

// decodeSettingsPatch 读设置类 PATCH 的请求体，返回把它盖到现有设置上的函数：没出现的字段不动，出现的字段整个替换
// （对象与数组不逐项合并）；nullable 里的字段给 null = 清除，其余字段不收 null。不是对象、未知字段或类型不对 → 400，
// ok 为 false。
func decodeSettingsPatch[T any](w http.ResponseWriter, r *http.Request, nullable ...string) (apply func(*T) error, ok bool) {
	invalid := func(msg string) (func(*T) error, bool) {
		WriteError(w, http.StatusBadRequest, "invalid_request", msg)
		return nil, false
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxJSONBody))
	if err != nil {
		return invalid("读取请求体失败: " + err.Error())
	}
	var patch map[string]json.RawMessage
	if err := json.Unmarshal(body, &patch); err != nil {
		return invalid("请求体不是有效 JSON 对象: " + err.Error())
	}
	if patch == nil {
		return invalid("请求体必须是 JSON 对象")
	}
	var shape T
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&shape); err != nil {
		return invalid("请求体不合法: " + err.Error())
	}
	for _, k := range slices.Sorted(maps.Keys(patch)) {
		if string(patch[k]) == "null" && !slices.Contains(nullable, k) {
			return invalid(k + ": must not be null")
		}
	}
	return func(cur *T) error {
		b, err := json.Marshal(cur)
		if err != nil {
			return err
		}
		var merged map[string]json.RawMessage
		if err := json.Unmarshal(b, &merged); err != nil {
			return err
		}
		maps.Copy(merged, patch)
		if b, err = json.Marshal(merged); err != nil {
			return err
		}
		var next T
		if err := json.Unmarshal(b, &next); err != nil {
			return err
		}
		*cur = next
		return nil
	}, true
}
