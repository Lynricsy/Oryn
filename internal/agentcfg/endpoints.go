package agentcfg

import (
	"errors"
	"slices"
	"strings"

	"gopkg.in/yaml.v3"
)

// Endpoint 是 models.yml 里的一个 provider。
type Endpoint struct {
	Key string
	// BaseURL 是上游地址；没有地址或结构有误时为空。
	BaseURL string
	// Explicit 为真表示地址是主人写的；否则取自内置表，是官方服务。
	Explicit bool
	// HasKey 表示写了 apiKey；OwnKey 表示它引用密钥库里自己的密钥，否则是环境变量名或命令。
	HasKey, OwnKey bool
}

// Endpoints 按键列出 models.yml 里的 provider；整份解析不了、或 providers 写成了别的形状时返回错误，不当成一个都没有。
func Endpoints(models []byte) ([]Endpoint, error) {
	doc, providers, err := parseModels(models)
	if err != nil {
		return nil, err
	}
	if providers == nil {
		if len(doc.Content) == 0 || isNull(doc.Content[0]) {
			return nil, nil
		}
		if doc.Content[0].Kind != yaml.MappingNode {
			return nil, errors.New("models.yml 顶层不是映射")
		}
		if p := mapGet(doc.Content[0], "providers"); p != nil && !isNull(p) {
			return nil, errors.New("models.yml 的 providers 不是映射")
		}
		return nil, nil
	}
	if err := expandAliases(doc); err != nil {
		return nil, err
	}
	var out []Endpoint
	for _, kv := range mapPairs(providers) {
		key, prov := kv[0].Value, kv[1]
		if prov.Kind != yaml.MappingNode {
			out = append(out, Endpoint{Key: key})
			continue
		}
		e := Endpoint{Key: key, BaseURL: providerBase(key, prov), Explicit: hasValue(mapGet(prov, "baseUrl"))}
		if ak := mapGet(prov, "apiKey"); hasValue(ak) {
			e.HasKey, e.OwnKey = true, ak.Value == SecretRef(ModelKeySecretName(key))
		}
		out = append(out, e)
	}
	slices.SortFunc(out, func(a, b Endpoint) int { return strings.Compare(a.Key, b.Key) })
	return out, nil
}
