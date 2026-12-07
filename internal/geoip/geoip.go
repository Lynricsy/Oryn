// Package geoip 按 IP 查所在地的 IANA 时区：读 MaxMind DB 格式城市库里的 `location.time_zone`。
// MaxMind 的 GeoLite2 City / GeoIP2 City、DB-IP 的商业版 IP to Location 带这个字段；DB-IP 免费的 City Lite 不带，
// 用它什么都查不到。
package geoip

import (
	"fmt"
	"net/netip"
	"time"
	_ "time/tzdata" // 宿主没有 zoneinfo 时也能校验时区名

	"github.com/oschwald/maxminddb-golang/v2"
)

// DB 是打开的城市库，方法可并发调用。nil *DB 什么都查不到。
type DB struct {
	r *maxminddb.Reader
}

// Open 以内存映射打开 path 处的城市库。更新库要换新文件（改名替换）后重启进程，不要原地改写。
func Open(path string) (*DB, error) {
	r, err := maxminddb.Open(path)
	if err != nil {
		return nil, fmt.Errorf("geoip: open %s: %w", path, err)
	}
	return &DB{r: r}, nil
}

// Close 释放城市库；之后不能再查。
func (d *DB) Close() error {
	if d == nil {
		return nil
	}
	return d.r.Close()
}

// Timezone 返回 ip 所在地的 IANA 时区。库里没有这个 IP、记录不带时区、记录损坏或时区名不是 Go 认得的 IANA 名时为空串。
func (d *DB) Timezone(ip netip.Addr) string {
	if d == nil || !ip.IsValid() {
		return ""
	}
	var rec struct {
		Location struct {
			TimeZone string `maxminddb:"time_zone"`
		} `maxminddb:"location"`
	}
	if err := d.r.Lookup(ip.Unmap()).Decode(&rec); err != nil {
		return ""
	}
	tz := rec.Location.TimeZone
	// "Local" 与 "" 是 LoadLocation 的特殊名字，不是 IANA 时区
	if tz == "" || tz == "Local" {
		return ""
	}
	if _, err := time.LoadLocation(tz); err != nil {
		return ""
	}
	return tz
}
