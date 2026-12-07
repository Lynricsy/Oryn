package geoip

import (
	"net/netip"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// testdata/city.mmdb 由 mmdbwriter 生成：203.0.113.0/24 → America/Los_Angeles，2001:db8:1::/48 → Asia/Tokyo，
// 198.51.100.0/24 只有国家没有时区，192.0.2.0/24 的时区名无效（Not/AZone）。
func TestTimezone(t *testing.T) {
	db, err := Open(filepath.Join("testdata", "city.mmdb"))
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, db.Close()) })

	for _, c := range []struct {
		name string
		ip   netip.Addr
		want string
	}{
		{"ipv4", netip.MustParseAddr("203.0.113.7"), "America/Los_Angeles"},
		{"ipv4-mapped ipv6", netip.MustParseAddr("::ffff:203.0.113.7"), "America/Los_Angeles"},
		{"ipv6", netip.MustParseAddr("2001:db8:1::5"), "Asia/Tokyo"},
		{"record without time_zone", netip.MustParseAddr("198.51.100.1"), ""},
		{"invalid zone name", netip.MustParseAddr("192.0.2.1"), ""},
		{"not in the database", netip.MustParseAddr("8.8.8.8"), ""},
		{"zero addr", netip.Addr{}, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			assert.Equal(t, c.want, db.Timezone(c.ip), "Timezone(%v)", c.ip)
		})
	}

	var none *DB
	assert.Empty(t, none.Timezone(netip.MustParseAddr("203.0.113.7")), "nil DB finds nothing")
	assert.NoError(t, none.Close())
}

func TestOpenMissing(t *testing.T) {
	_, err := Open(filepath.Join(t.TempDir(), "absent.mmdb"))
	assert.ErrorContains(t, err, "geoip: open")
}
