package diskwatch

import (
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const gib = int64(1) << 30

// 快满时提醒一次，阈值附近来回不重复，真正恢复后撤下。
func TestLowOnceUntilRecovered(t *testing.T) {
	changes := 0
	w := New("/data", func() { changes++ })
	total, free := 1000*gib, 60*gib
	var fail error
	w.statfs = func(dir string) (int64, int64, error) {
		assert.Equal(t, "/data", dir)
		return free, total, fail
	}
	at := func(f int64) {
		free = f * gib
		w.check()
	}

	at(51)
	assert.Nil(t, w.Low())
	at(49)
	require.NotNil(t, w.Low())
	assert.Equal(t, 49*gib, w.Low().FreeBytes)
	assert.Equal(t, total, w.Low().TotalBytes)
	for _, f := range []int64{51, 49, 69, 48} {
		at(f)
		require.NotNil(t, w.Low(), "剩余 %d GiB", f)
	}
	assert.Equal(t, 1, changes, "阈值附近来回只提醒一次")

	fail = errors.New("io")
	at(900)
	assert.NotNil(t, w.Low(), "读不到时保持原状")
	fail = nil
	at(71)
	assert.Nil(t, w.Low())
	assert.Equal(t, 2, changes)

	// 小盘：比例还够，但不足 1 GiB
	total = 10 * gib
	free = gib - 1
	w.check()
	assert.NotNil(t, w.Low())
	assert.Equal(t, 3, changes)
}

func TestStatfsReadsRealDisk(t *testing.T) {
	free, total, err := statfs(t.TempDir())
	require.NoError(t, err)
	assert.Positive(t, total)
	assert.LessOrEqual(t, free, total)
}
