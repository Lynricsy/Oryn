package providerrt

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/config"
)

// 损坏的原容器只在保留期过了、并且救出来的新容器确实在用时才删：新容器不见了、换了别的、又坏了、从没启动过或还没清完多余文件，都留着。
func TestDropRescuedChecksReplacement(t *testing.T) {
	const orb, cid = "orb-x", "0123456789abcdef"
	const old = orb + deadInfix + "feedfacecafe"
	past, future := time.Now().Add(-time.Minute), time.Now().Add(time.Hour)
	for name, tc := range map[string]struct {
		state string // `container inspect` 对 orb-x 的回答
		until time.Time
		purge []string
		drop  bool
	}{
		"在用":     {cid + " running 2026-12-01T00:00:00Z", past, nil, true},
		"停着也算":   {cid + " exited 2026-12-01T00:00:00Z", past, nil, true},
		"没到期":    {cid + " running 2026-12-01T00:00:00Z", future, nil, false},
		"新容器不见了": {"missing", past, nil, false},
		"不是那一个":  {"fedcba9876543210 running 2026-12-01T00:00:00Z", past, nil, false},
		"又坏了":    {cid + " dead 2026-12-01T00:00:00Z", past, nil, false},
		"从没启动过":  {cid + " created 0001-01-01T00:00:00Z", past, nil, false},
		"还没清完":   {cid + " running 2026-12-01T00:00:00Z", past, []string{"/opt/stray"}, false},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFakeDocker(t)
			f.set(t, tc.state, true)
			f.write(t, "ps", orb+"\n"+old+"\n")
			d := NewDocker(config.Docker{})
			d.SetStateDir(filepath.Join(t.TempDir(), "state"))
			require.NoError(t, d.ledger.save(orb, orbRecord{Container: cid, Purge: tc.purge,
				Rescue: &apigen.JobRescue{Container: old, Until: apigen.TimestampMs(tc.until.UnixMilli())}}))
			d.dropRescued(t.Context())
			rec, ok, err := d.ledger.load(orb)
			require.NoError(t, err)
			require.True(t, ok)
			if tc.drop {
				assert.Contains(t, f.log(t), "rm -f "+old)
				assert.Nil(t, rec.Rescue)
			} else {
				assert.NotContains(t, f.log(t), "rm -f "+old)
				assert.NotNil(t, rec.Rescue)
			}
		})
	}
}
