// Package contentsearch 统一工作区与项目镜像搜索的参数和结果边界。
package contentsearch

import (
	"errors"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Lynricsy/Oryn/internal/apigen"
)

const (
	Timeout      = 15 * time.Second
	MaxLineRunes = 400
)

// Options 的 Path 由各来源按自己的目录边界校验。
type Options struct {
	Query, Path string
	Regex, Case bool
	Limit       int
}

// Parse 只接收单行查询，避免 Git 把换行分隔的内容解释成多个模式。
func Parse(q url.Values) (Options, error) {
	o := Options{Query: q.Get("q"), Path: q.Get("path"), Limit: 200}
	if o.Query == "" || strings.ContainsAny(o.Query, "\x00\r\n") || !utf8.ValidString(o.Query) || utf8.RuneCountInString(o.Query) > 4096 {
		return o, errors.New("q 须为 1 至 4096 个字符的单行文本")
	}
	var err error
	if q.Has("regex") {
		o.Regex, err = strconv.ParseBool(q.Get("regex"))
		if err != nil {
			return o, errors.New("regex 须为布尔值")
		}
	}
	if q.Has("case") {
		o.Case, err = strconv.ParseBool(q.Get("case"))
		if err != nil {
			return o, errors.New("case 须为布尔值")
		}
	}
	if q.Has("limit") {
		n, err := strconv.Atoi(q.Get("limit"))
		if err != nil || n < 1 {
			return o, errors.New("limit 须为正整数")
		}
		o.Limit = min(n, 1000)
	}
	return o, nil
}

// Collector 顺序接收搜索进程按文件连续输出的命中行。
type Collector struct {
	remaining int
	result    apigen.ContentSearchResult
}

func New(limit int) *Collector {
	return &Collector{remaining: limit, result: apigen.ContentSearchResult{Files: []apigen.ContentSearchFile{}}}
}

// Add 在看到上限之外的第一行时返回 false；此时可以终止搜索进程。
func (c *Collector) Add(path string, line, col int, text string) bool {
	if c.remaining == 0 {
		c.result.Truncated = true
		return false
	}
	c.remaining--
	files := c.result.Files
	if len(files) == 0 || files[len(files)-1].Path != path {
		files = append(files, apigen.ContentSearchFile{Path: path})
		c.result.Files = files
	}
	text = strings.TrimSuffix(strings.TrimSuffix(text, "\n"), "\r")
	if len(text) > MaxLineRunes {
		n := 0
		for i := range text {
			if n == MaxLineRunes {
				text = strings.Clone(text[:i])
				break
			}
			n++
		}
	}
	f := &files[len(files)-1]
	f.Matches = append(f.Matches, apigen.ContentSearchMatch{Line: line, Col: col, Text: text})
	return true
}

func (c *Collector) Result() apigen.ContentSearchResult { return c.result }
