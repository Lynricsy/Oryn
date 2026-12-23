package sessiondigest

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func sum(lines ...string) string {
	d := New()
	for _, l := range lines {
		d.Add([]byte(l))
	}
	return d.Sum()
}

func TestDigest(t *testing.T) {
	assert.Equal(t, Empty, sum())
	assert.Equal(t, sum("a", "b", "c"), func() string {
		d := Resume(sum("a"))
		d.Add([]byte("b"))
		d = Resume(d.Sum())
		d.Add([]byte("c"))
		return d.Sum()
	}(), "与分批无关")
	assert.NotEqual(t, sum("ab", "c"), sum("a", "bc"))
	assert.NotEqual(t, sum("a", "b"), sum("b", "a"))
	assert.Equal(t, sum("a"), sum(`{"type":"title","v":1,"title":"新"}`, "a", "  "), "标题槽与空白行不计入")
	assert.Nil(t, Resume(""))
	assert.Nil(t, Resume("zz"))

	// 非法 UTF-8：控制面拿到的是经 JSON 传送后的行，两边的值仍须相同
	raw := "x\xff\xfe\xe4\xb8y"
	enc, err := json.Marshal(raw)
	require.NoError(t, err)
	var sent string
	require.NoError(t, json.Unmarshal(enc, &sent))
	assert.Equal(t, sum(raw), sum(sent))
}
