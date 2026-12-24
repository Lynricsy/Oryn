package agentcfg

import (
	"bytes"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"

	"gopkg.in/yaml.v3"
)

// ErrNotMapping 表示配置不是能解析的 YAML 映射。
var ErrNotMapping = errors.New("config is not a YAML mapping")

// KeyChange 是 config.yml 的一个键在 mine 里相对 base 的改动。
type KeyChange struct {
	Path []string
	// Cur 与 Mine 是这个键现在的值与改成的值（YAML 片段，带键名）；没有这个键时为空串。
	Cur, Mine string
	// Conflict 表示 cur 也改过这个键。
	Conflict bool
	mine     *yaml.Node
}

// KeyChanges 逐键比较：映射一路展开，标量与列表整个算一个值。两边已经一样的不列。次序固定：先按 mine 的，再是 mine 删掉的。
func KeyChanges(base, cur, mine []byte) ([]KeyChange, error) {
	b, was, err := leaves(base)
	if err != nil {
		return nil, err
	}
	m, order, err := leaves(mine)
	if err != nil {
		return nil, err
	}
	curDoc, err := mapping(cur)
	if err != nil {
		return nil, err
	}
	for _, l := range was {
		if _, ok := m[l.id]; !ok {
			order = append(order, l)
		}
	}
	var out []KeyChange
	for _, l := range order {
		old, now := b[l.id].val, m[l.id].val
		if reflect.DeepEqual(old, now) {
			continue
		}
		have := lookup(curDoc.Content[0], l.path)
		var haveVal any
		if have != nil {
			if err := have.Decode(&haveVal); err != nil {
				return nil, fmt.Errorf("%w: %w", ErrNotMapping, err)
			}
		}
		if reflect.DeepEqual(haveVal, now) {
			continue
		}
		c := KeyChange{Path: l.path, mine: m[l.id].node, Conflict: !reflect.DeepEqual(haveVal, old)}
		if c.Cur, err = snippet(l.path, have); err != nil {
			return nil, err
		}
		if c.Mine, err = snippet(l.path, c.mine); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, nil
}

// ApplyKeys 把 changes 写进 cur，其余的键与注释不动。
func ApplyKeys(cur []byte, changes []KeyChange) ([]byte, error) {
	doc, err := mapping(cur)
	if err != nil {
		return nil, err
	}
	// 先删后写：标量换成映射时，旧键的删除不能带走刚写进去的
	for _, c := range changes {
		if c.mine == nil {
			remove(doc.Content[0], c.Path)
		}
	}
	for _, c := range changes {
		if c.mine != nil {
			set(doc.Content[0], c.Path, c.mine)
		}
	}
	return encode(doc)
}

type leaf struct {
	id   string
	path []string
	node *yaml.Node
	val  any
}

func leaves(content []byte) (map[string]leaf, []leaf, error) {
	doc, err := mapping(content)
	if err != nil {
		return nil, nil, err
	}
	all, order := map[string]leaf{}, []leaf{}
	var add func(path []string, n *yaml.Node) error
	add = func(path []string, n *yaml.Node) error {
		if n.Kind == yaml.MappingNode && (len(n.Content) > 0 || len(path) == 0) {
			for _, kv := range mapPairs(n) {
				if err := add(append(slices.Clone(path), kv[0].Value), kv[1]); err != nil {
					return err
				}
			}
			return nil
		}
		l := leaf{id: strings.Join(path, "\x00"), path: path, node: n}
		if err := n.Decode(&l.val); err != nil {
			return fmt.Errorf("%w: %w", ErrNotMapping, err)
		}
		all[l.id] = l
		order = append(order, l)
		return nil
	}
	return all, order, add(nil, doc.Content[0])
}

// mapping 解析出顶层映射并展开别名；空文件当作空映射。
func mapping(content []byte) (*yaml.Node, error) {
	var doc yaml.Node
	if err := yaml.Unmarshal(content, &doc); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrNotMapping, err)
	}
	if doc.Kind == 0 || doc.Content[0].Tag == "!!null" {
		// 只有注释的文件解析出来没有内容，注释记在文档节点上
		return &yaml.Node{
			Kind: yaml.DocumentNode, HeadComment: doc.HeadComment, FootComment: doc.FootComment,
			Content: []*yaml.Node{{Kind: yaml.MappingNode, Tag: "!!map"}},
		}, nil
	}
	if doc.Content[0].Kind != yaml.MappingNode {
		return nil, ErrNotMapping
	}
	if err := expandAliases(&doc); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrNotMapping, err)
	}
	return &doc, nil
}

func lookup(m *yaml.Node, path []string) *yaml.Node {
	for _, k := range path {
		if m == nil || m.Kind != yaml.MappingNode {
			return nil
		}
		m = mapGet(m, k)
	}
	return m
}

func set(m *yaml.Node, path []string, v *yaml.Node) {
	for i, k := range path {
		next := mapGet(m, k)
		if i == len(path)-1 {
			if next != nil {
				line := next.LineComment
				*next = *v
				next.LineComment = line
				return
			}
			next = v
		} else if next == nil {
			next = &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
		} else if next.Kind != yaml.MappingNode {
			*next = yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
		}
		if mapGet(m, k) == nil {
			m.Style &^= yaml.FlowStyle
			m.Content = append(m.Content, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: k}, next)
		}
		m = next
	}
}

// remove 删掉一个键，连同因此变空的上级。
func remove(m *yaml.Node, path []string) {
	if len(path) > 1 {
		next := mapGet(m, path[0])
		if next == nil || next.Kind != yaml.MappingNode {
			return
		}
		remove(next, path[1:])
		if len(next.Content) > 0 {
			return
		}
	}
	mapDelete(m, path[0])
}

func snippet(path []string, v *yaml.Node) (string, error) {
	if v == nil {
		return "", nil
	}
	root := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
	c := *v
	set(root, path, &c)
	b, err := encode(root)
	return string(bytes.TrimSuffix(b, []byte("\n"))), err
}
