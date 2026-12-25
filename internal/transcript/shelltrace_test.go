package transcript

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestWithoutTrace(t *testing.T) {
	const trace = `"trace":{"v":1,"seq":2,"script":"echo \"}\" \\","units":[{"a":{}}],"history":[{"t":"}{"}]}`
	for name, c := range map[string][2]string{
		"末尾":     {`{"details":{"exitCode":0,` + trace + `},"x":1}`, `{"details":{"exitCode":0},"x":1}`},
		"开头":     {`{"details":{` + trace + `,"orynPseudo":{"v":1}}}`, `{"details":{"orynPseudo":{"v":1}}}`},
		"唯一":     {`{"details":{` + trace + `}}`, `{"details":{}}`},
		"多份":     {`[{"a":1,` + trace + `},{` + trace + `,"b":2}]`, `[{"a":1},{"b":2}]`},
		"别的工具的":  {`{"trace":["a"],"b":{"trace":"x"}}`, `{"trace":["a"],"b":{"trace":"x"}}`},
		"文字里提到的": {`{"text":"{\"trace\":{\"v\":1}}"}`, `{"text":"{\"trace\":{\"v\":1}}"}`},
		"不完整":    {`{"details":{"trace":{"v":1`, `{"details":{"trace":{"v":1`},
	} {
		assert.Equal(t, c[1], string(WithoutTrace([]byte(c[0]))), name)
	}
}
