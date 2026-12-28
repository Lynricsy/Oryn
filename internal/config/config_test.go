package config

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestLinkConfig(t *testing.T) {
	c := DefaultOrynd()
	c.PublicURL = "https://oryn.example.com"
	c.DataDir = t.TempDir()
	assert.Equal(t, filepath.Join(c.DataDir, "link"), c.LinkDir())
	assert.Equal(t, 54321, c.LinkPort())
	c.Link = Link{CLIPath: "/usr/bin/link-cli", Dir: "/srv/link", Port: 65535}
	require.NoError(t, c.Validate())
	assert.Equal(t, "/srv/link", c.LinkDir())
	assert.Equal(t, 65535, c.LinkPort())
	for _, cfg := range []Link{{Port: -1}, {Port: 65536}, {Dir: "rel"}, {CLIPath: "link-cli"}} {
		c.Link = cfg
		assert.Error(t, c.Validate(), "%+v", cfg)
	}
}

func TestValidatePortalDomain(t *testing.T) {
	cases := []struct {
		public, domain string
		ok             bool
	}{
		{"https://oryn.example.com", "", true},
		{"https://oryn.example.com", "orb.example.com", true},
		{"http://localhost:7600", "localhost", true},             // 主域名等于 portal_domain 本身：允许
		{"https://example.com", "example.com", true},             // 同上
		{"https://a.b.orb.example.com", "orb.example.com", true}, // 多级子域不会被当成 portal 主机
		{"https://oryn.orb.example.com", "orb.example.com", false},
		{"https://ORYN.orb.example.com.", "orb.example.com", false},
		{"https://oryn.example.com", "Orb.example.com", false},
		{"https://oryn.example.com", "orb.example.com.", false},
		{"https://oryn.example.com", "orb.example.com:443", false},
		{"https://oryn.example.com", "-orb.example.com", false},
		{"https://oryn.example.com", "*.orb.example.com", false},
	}
	for _, c := range cases {
		cfg := DefaultOrynd()
		cfg.PublicURL = c.public
		cfg.PortalDomain = c.domain
		err := cfg.Validate()
		if c.ok {
			assert.NoError(t, err, "%s + %s", c.public, c.domain)
		} else {
			assert.Error(t, err, "%s + %s", c.public, c.domain)
		}
	}
}

// M28：push.gateway.url 只能是不带路径的 origin（https，或回环主机的 http）；空串关闭。
func TestValidatePushGatewayURL(t *testing.T) {
	assert.Equal(t, "https://push.oryn.best", DefaultOrynd().Push.Gateway.URL, "缺省为官方网关")
	for raw, ok := range map[string]bool{
		"":                           true, // 关闭网关
		"https://push.oryn.best":     true,
		"https://push.example:8443":  true,
		"http://localhost:7700":      true,
		"http://127.0.0.1:7700":      true,
		"http://[::1]:7700":          true,
		"http://push.example":        false,
		"http://10.0.0.1:7700":       false,
		"https://push.oryn.best/":    false,
		"https://push.oryn.best/v1":  false,
		"https://push.oryn.best?x=1": false,
		"https://push.oryn.best#x":   false,
		"https://u:p@push.oryn.best": false,
		"ftp://push.oryn.best":       false,
		"push.oryn.best":             false,
		"https://":                   false,
	} {
		cfg := DefaultOrynd()
		cfg.PublicURL = "https://oryn.example.com"
		cfg.Push.Gateway.URL = raw
		if ok {
			assert.NoError(t, cfg.Validate(), "%q", raw)
		} else {
			assert.Error(t, cfg.Validate(), "%q", raw)
		}
	}
}

// M28 删除了 FCM 直发：仍带 push.fcm 的旧配置因严格解析拒绝启动；push.gateway.url 可读取、可置空关闭。
func TestLoadRejectsPushFCM(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "orynd.yaml")
	write := func(push string) {
		require.NoError(t, os.WriteFile(path, []byte("public_url: https://oryn.example.com\ndata_dir: "+dir+"\npush:\n"+push), 0o600))
	}
	write("  fcm:\n    service_account_secret: fcm/service-account\n")
	_, err := LoadOrynd(path)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "fcm")

	write("  gateway:\n    url: http://localhost:7700\n")
	c, err := LoadOrynd(path)
	require.NoError(t, err)
	assert.Equal(t, "http://localhost:7700", c.Push.Gateway.URL)

	write("  gateway:\n    url: \"\"\n")
	c, err = LoadOrynd(path)
	require.NoError(t, err)
	assert.Empty(t, c.Push.Gateway.URL, "空串关闭网关")
}

// M9：协调宿主与定时的校验、默认值与路径解析。
func TestValidateCoordinatorAndSchedule(t *testing.T) {
	base := func() Orynd {
		c := DefaultOrynd()
		c.PublicURL = "https://oryn.example.com"
		return c
	}
	assert.NoError(t, base().Validate())
	for name, mod := range map[string]func(*Orynd){
		"端口为 0":           func(c *Orynd) { c.Coordinator.EgressPort = 0 },
		"端口越界":            func(c *Orynd) { c.Coordinator.EgressPort = 65536 },
		"model 不含 /":      func(c *Orynd) { c.Coordinator.Model = "sonnet" },
		"omp_path 为空":     func(c *Orynd) { c.Coordinator.OmpPath = "" },
		"默认 provider 保留名": func(c *Orynd) { c.OrbDefaults.Provider = "@host" },
		"失败上限 < 1":        func(c *Orynd) { c.Schedule.MaxFailures = 0 },
		"送达超时 < 1m":       func(c *Orynd) { c.Schedule.DeliverTimeout = Duration(30 * time.Second) },
	} {
		c := base()
		mod(&c)
		assert.Error(t, c.Validate(), name)
	}
	c := base()
	c.Coordinator.Model = "anthropic/claude-sonnet"
	assert.NoError(t, c.Validate())
	assert.True(t, c.Coordinator.Verify(), "verify_omp 缺省为真")
	no := false
	c.Coordinator.VerifyOmp = &no
	assert.False(t, c.Coordinator.Verify())
	c.DataDir = "/srv/oryn"
	assert.Equal(t, "/srv/oryn/coordinator", c.CoordinatorDir())
	assert.Equal(t, "/srv/oryn/model-catalog", c.ModelCatalogDir())
	c.Coordinator.Dir = "/x/coord"
	assert.Equal(t, "/x/coord", c.CoordinatorDir())
}

func TestLoadOryndCoordinatorPaths(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	path := filepath.Join(dir, "orynd.yaml")
	require.NoError(t, os.WriteFile(path, []byte("public_url: https://oryn.example.com\ndata_dir: data\ncoordinator:\n  omp_path: bin/omp\n  dir: coord\n  egress_port: 7999\n  verify_omp: false\n"), 0o600))
	c, err := LoadOrynd(path)
	require.NoError(t, err)
	assert.Equal(t, filepath.Join(dir, "bin/omp"), c.Coordinator.OmpPath)
	assert.Equal(t, filepath.Join(dir, "coord"), c.Coordinator.Dir)
	assert.Equal(t, 7999, c.Coordinator.EgressPort)
	assert.Equal(t, "", c.Coordinator.User, "未写的键保持默认：空 = root 部署时自动使用本实例的专用账号")
	assert.False(t, c.Coordinator.Verify())
	assert.Equal(t, 3, c.Schedule.MaxFailures)
}

// M10：stats.retention 的默认值、校验与 YAML 读取。
func TestStatsRetention(t *testing.T) {
	d := DefaultOrynd()
	assert.Equal(t, 720*time.Hour, d.Stats.Retention.Samples.D())
	assert.Equal(t, 8760*time.Hour, d.Stats.Retention.Events.D())
	assert.Zero(t, d.Stats.Retention.Usage.D(), "用量默认永久")

	base := func() Orynd {
		c := DefaultOrynd()
		c.PublicURL = "https://oryn.example.com"
		return c
	}
	for name, mod := range map[string]func(*Orynd){
		"samples < 24h": func(c *Orynd) { c.Stats.Retention.Samples = Duration(23 * time.Hour) },
		"events < 24h":  func(c *Orynd) { c.Stats.Retention.Events = Duration(time.Hour) },
		"usage 为负":      func(c *Orynd) { c.Stats.Retention.Usage = Duration(-48 * time.Hour) },
	} {
		c := base()
		mod(&c)
		assert.Error(t, c.Validate(), name)
	}
	c := base()
	c.Stats.Retention = StatsRetention{Samples: 0, Events: Duration(24 * time.Hour), Usage: Duration(90 * 24 * time.Hour)}
	assert.NoError(t, c.Validate(), "0 = 永久；恰好 24h 合法")

	dir := t.TempDir()
	path := filepath.Join(dir, "orynd.yaml")
	require.NoError(t, os.WriteFile(path, []byte("public_url: https://oryn.example.com\ndata_dir: "+dir+"\nstats:\n  retention:\n    samples: 48h\n    usage: 2160h\n"), 0o600))
	got, err := LoadOrynd(path)
	require.NoError(t, err)
	assert.Equal(t, 48*time.Hour, got.Stats.Retention.Samples.D())
	assert.Equal(t, 8760*time.Hour, got.Stats.Retention.Events.D(), "未写的键保持默认")
	assert.Equal(t, 2160*time.Hour, got.Stats.Retention.Usage.D())

	require.NoError(t, os.WriteFile(path, []byte("public_url: https://oryn.example.com\ndata_dir: "+dir+"\nstats:\n  retention:\n    samples: 1h\n"), 0o600))
	_, err = LoadOrynd(path)
	assert.ErrorContains(t, err, "stats.retention.samples")
}

// M11a：snapshots / pool 的默认值、校验与 YAML 读取（未写的键保持默认）。
func TestSnapshotsAndPool(t *testing.T) {
	d := DefaultOrynd()
	assert.Equal(t, Snapshots{Enabled: true, MaxAge: Duration(72 * time.Hour), MaxDepth: 16, MinSetup: Duration(10 * time.Second), MaxTotalGB: 40,
		Prebuild: Prebuild{Enabled: true, Debounce: Duration(time.Minute), MinInterval: Duration(15 * time.Minute), MaxConcurrent: 1, MaxTotal: 4,
			RenewBefore: Duration(12 * time.Hour), PollInterval: Duration(10 * time.Minute), FailureBackoff: Duration(time.Hour)}}, d.Snapshots,
		"max_snapshot_gb 缺省 0 = 未设置")
	assert.Equal(t, Pool{MaxTotal: 2, MaxAge: Duration(12 * time.Hour), ActiveWindow: Duration(72 * time.Hour)}, d.Pool)
	assert.Equal(t, int64(40)<<30, d.Snapshots.MaxTotalBytes())
	assert.Equal(t, int64(10)<<30, d.Snapshots.MaxSnapshotBytes(), "未设置时取 min(10, max_total_gb)")
	assert.Equal(t, int64(3)<<30, Snapshots{MaxTotalGB: 3}.MaxSnapshotBytes(), "max_total_gb 小于 10 时取 max_total_gb")
	assert.Equal(t, int64(7)<<30, Snapshots{MaxTotalGB: 3, MaxSnapshotGB: 7}.MaxSnapshotBytes(), "显式值原样换算")

	base := func() Orynd {
		c := DefaultOrynd()
		c.PublicURL = "https://oryn.example.com"
		return c
	}
	for name, mod := range map[string]func(*Orynd){
		"snapshots.max_age 为 0":                 func(c *Orynd) { c.Snapshots.MaxAge = 0 },
		"snapshots.min_setup 为负":                func(c *Orynd) { c.Snapshots.MinSetup = Duration(-time.Second) },
		"snapshots.max_depth 为 0":               func(c *Orynd) { c.Snapshots.MaxDepth = 0 },
		"snapshots.max_depth 超 64":              func(c *Orynd) { c.Snapshots.MaxDepth = 65 },
		"snapshots.max_total_gb 为 0":            func(c *Orynd) { c.Snapshots.MaxTotalGB = 0 },
		"snapshots.max_snapshot_gb 为负":          func(c *Orynd) { c.Snapshots.MaxSnapshotGB = -1 },
		"snapshots.max_snapshot_gb 超 max_total": func(c *Orynd) { c.Snapshots.MaxSnapshotGB = 41 },
		"pool.max_total 为负":                     func(c *Orynd) { c.Pool.MaxTotal = -1 },
		"pool.max_total 超 16":                   func(c *Orynd) { c.Pool.MaxTotal = 17 },
		"pool.max_age 为 0":                      func(c *Orynd) { c.Pool.MaxAge = 0 },
		"pool.active_window 为负":                 func(c *Orynd) { c.Pool.ActiveWindow = Duration(-time.Hour) },
		"prebuild.min_interval 小于 debounce":     func(c *Orynd) { c.Snapshots.Prebuild.MinInterval = Duration(time.Second) },
		"prebuild.max_concurrent 为 0":           func(c *Orynd) { c.Snapshots.Prebuild.MaxConcurrent = 0 },
		"prebuild.max_total 超 32":               func(c *Orynd) { c.Snapshots.Prebuild.MaxTotal = 33 },
		"prebuild.renew_before 不小于 max_age":     func(c *Orynd) { c.Snapshots.Prebuild.RenewBefore = c.Snapshots.MaxAge },
		"prebuild.poll_interval 小于 1m":          func(c *Orynd) { c.Snapshots.Prebuild.PollInterval = Duration(time.Second) },
		"prebuild.failure_backoff 为 0":          func(c *Orynd) { c.Snapshots.Prebuild.FailureBackoff = 0 },
	} {
		c := base()
		mod(&c)
		assert.Error(t, c.Validate(), name)
	}
	c := base()
	c.Snapshots.MaxDepth, c.Pool.MaxTotal = 64, 0
	assert.NoError(t, c.Validate(), "max_depth = 64 与 pool.max_total = 0（关闭预热池）合法")
	c.Snapshots.MaxDepth, c.Pool.MaxTotal = 1, 16
	assert.NoError(t, c.Validate(), "边界值合法")
	c.Snapshots.MaxSnapshotGB = 0
	assert.NoError(t, c.Validate(), "显式 max_snapshot_gb = 0 视为未设置")
	c.Snapshots.MaxSnapshotGB = 1
	assert.NoError(t, c.Validate(), "max_snapshot_gb = 1 合法")
	c.Snapshots.MaxSnapshotGB = c.Snapshots.MaxTotalGB
	assert.NoError(t, c.Validate(), "max_snapshot_gb = max_total_gb 合法")

	dir := t.TempDir()
	path := filepath.Join(dir, "orynd.yaml")
	require.NoError(t, os.WriteFile(path, []byte("public_url: https://oryn.example.com\ndata_dir: "+dir+
		"\nsnapshots: {min_setup: 1s, enabled: false, prebuild: {debounce: 2m}}\npool: {max_total: 0}\n"), 0o600))
	got, err := LoadOrynd(path)
	require.NoError(t, err)
	assert.False(t, got.Snapshots.Enabled)
	assert.Equal(t, time.Second, got.Snapshots.MinSetup.D())
	assert.Equal(t, 72*time.Hour, got.Snapshots.MaxAge.D(), "未写的键保持默认")
	assert.Equal(t, 16, got.Snapshots.MaxDepth)
	assert.Equal(t, 0, got.Pool.MaxTotal)
	assert.Equal(t, 12*time.Hour, got.Pool.MaxAge.D())
	assert.Equal(t, 0, got.Snapshots.MaxSnapshotGB, "未写的键保持默认（0 = 未设置）")
	assert.Equal(t, 2*time.Minute, got.Snapshots.Prebuild.Debounce.D())
	assert.True(t, got.Snapshots.Prebuild.Enabled, "prebuild 未写的键保持默认")
	assert.Equal(t, 15*time.Minute, got.Snapshots.Prebuild.MinInterval.D())

	// X9 回归：只写了小于 10 的 max_total_gb 的旧配置照常加载，单快照上限随之取 max_total_gb。
	require.NoError(t, os.WriteFile(path, []byte("public_url: https://oryn.example.com\ndata_dir: "+dir+"\nsnapshots: {max_total_gb: 1}\n"), 0o600))
	got, err = LoadOrynd(path)
	require.NoError(t, err)
	assert.Equal(t, int64(1)<<30, got.Snapshots.MaxSnapshotBytes())
	require.NoError(t, os.WriteFile(path, []byte("public_url: https://oryn.example.com\ndata_dir: "+dir+"\nsnapshots: {max_snapshot_gb: 0}\n"), 0o600))
	got, err = LoadOrynd(path)
	require.NoError(t, err, "显式 0 视为自动")
	assert.Equal(t, int64(10)<<30, got.Snapshots.MaxSnapshotBytes())

	for body, want := range map[string]string{
		"snapshots: {max_depth: 100}\n":                        "snapshots.max_depth",
		"snapshots: {max_total_gb: 0}\n":                       "snapshots.max_total_gb",
		"snapshots: {max_snapshot_gb: 41}\n":                   "snapshots.max_snapshot_gb", // 大于默认 max_total_gb 40
		"snapshots: {max_snapshot_gb: -1}\n":                   "snapshots.max_snapshot_gb",
		"snapshots: {max_total_gb: 20, max_snapshot_gb: 21}\n": "snapshots.max_snapshot_gb",
		"pool: {max_total: 17}\n":                              "pool.max_total",
		"pool: {active_window: 0s}\n":                          "pool.active_window",
		"snapshots: {max_age_hours: 1}\n":                      "max_age_hours", // 严格解码：未知键报错
	} {
		require.NoError(t, os.WriteFile(path, []byte("public_url: https://oryn.example.com\ndata_dir: "+dir+"\n"+body), 0o600))
		_, err = LoadOrynd(path)
		assert.ErrorContains(t, err, want, body)
	}
}

// M11a 审查修复：orb_tls 的默认值、校验与 YAML 读取。
func TestOrbTLS(t *testing.T) {
	d := DefaultOrynd()
	assert.Empty(t, d.OrbTLS.Listen, "缺省不开 TLS 监听")
	assert.Empty(t, d.OrbTLS.Hosts)

	base := func() Orynd {
		c := DefaultOrynd()
		c.PublicURL = "https://oryn.example.com"
		return c
	}
	for name, tc := range map[string]OrbTLS{
		"listen 无端口":   {Listen: []string{"172.18.0.1"}},
		"listen 主机名":   {Listen: []string{"localhost:7643"}},
		"listen 空主机":   {Listen: []string{":7643"}},
		"listen 端口非数字": {Listen: []string{"172.18.0.1:https"}},
		"listen 端口为 0": {Listen: []string{"172.18.0.1:0"}},
		"listen 端口超范围": {Listen: []string{"172.18.0.1:70000"}},
		"hosts 空串":     {Listen: []string{"172.18.0.1:7643"}, Hosts: []string{""}},
		"hosts 带端口":    {Hosts: []string{"oryn.example.com:443"}},
		"hosts 带通配":    {Hosts: []string{"*.example.com"}},
	} {
		c := base()
		c.OrbTLS = tc
		assert.ErrorContains(t, c.Validate(), "orb_tls", name)
	}
	c := base()
	c.OrbTLS = OrbTLS{
		Listen: []string{"172.18.0.1:7643", "[::1]:7643", "172.18.0.1:7644"},
		Hosts:  []string{"oryn.example.com", "10.0.0.5", "host.docker.internal"},
	}
	require.NoError(t, c.Validate())
	ips := c.OrbTLS.ListenIPs()
	require.Len(t, ips, 2, "同一 IP 只出现一次")
	assert.Equal(t, "172.18.0.1", ips[0].String())
	assert.Equal(t, "::1", ips[1].String())

	dir := t.TempDir()
	path := filepath.Join(dir, "orynd.yaml")
	require.NoError(t, os.WriteFile(path, []byte("public_url: https://oryn.example.com\ndata_dir: "+dir+
		"\norb_tls: {listen: [\"172.18.0.1:7643\"], hosts: [oryn.example.com]}\n"), 0o600))
	got, err := LoadOrynd(path)
	require.NoError(t, err)
	assert.Equal(t, OrbTLS{Listen: []string{"172.18.0.1:7643"}, Hosts: []string{"oryn.example.com"}}, got.OrbTLS)

	for body, want := range map[string]string{
		"orb_tls: {listen: [\"example.com:7643\"]}\n": "主机部分必须是 IP",
		"orb_tls: {listen: [\"172.18.0.1\"]}\n":       "orb_tls.listen",
		"orb_tls: {sans: [a]}\n":                      "sans", // 严格解码：未知键报错
	} {
		require.NoError(t, os.WriteFile(path, []byte("public_url: https://oryn.example.com\ndata_dir: "+dir+"\n"+body), 0o600))
		_, err = LoadOrynd(path)
		assert.ErrorContains(t, err, want, body)
	}
}

// M11a：docker.types.<name>.runtime / nested_docker 的读取与校验。
func TestDockerTypeRuntime(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "provider.yaml")
	load := func(types string) (Provider, error) {
		require.NoError(t, os.WriteFile(path, []byte("url: http://127.0.0.1:7600\ntoken_file: /tmp/t\ndocker:\n  default_type: small\n  types:\n"+types), 0o600))
		return LoadProvider(path)
	}

	c, err := load("    small: {cpus: 2, memory: 4g}\n    dind: {cpus: 4, memory: 8g, runtime: sysbox-runc, nested_docker: true}\n    sys: {cpus: 2, memory: 4g, runtime: sysbox-runc}\n")
	require.NoError(t, err)
	assert.Equal(t, DockerType{CPUs: 4, Memory: "8g", Runtime: SysboxRuntime, NestedDocker: true}, c.Docker.Types["dind"])
	assert.Equal(t, DockerType{CPUs: 2, Memory: "4g", Runtime: SysboxRuntime}, c.Docker.Types["sys"], "只换 runtime、不开嵌套 Docker 合法")
	assert.Equal(t, DockerType{CPUs: 2, Memory: "4g"}, c.Docker.Types["small"])

	_, err = load("    small: {cpus: 2, memory: 4g, nested_docker: true}\n")
	assert.ErrorContains(t, err, "nested_docker 需要 runtime: sysbox-runc")
	assert.ErrorContains(t, err, "docs/deploy.md")

	_, err = load("    small: {cpus: 2, memory: 4g, runtime: runc-foo}\n")
	assert.ErrorContains(t, err, `docker.types.small.runtime "runc-foo" 无效`)

	_, err = load("    small: {cpus: 2, memory: 4g, runtime: runc-foo, nested_docker: true}\n")
	assert.ErrorContains(t, err, "runtime")
	assert.ErrorContains(t, err, "nested_docker 需要")

	_, err = load("    small: {cpus: 2, memory: 4g, privileged: true}\n")
	assert.ErrorContains(t, err, "privileged", "严格解码：未知键报错")
}

// docker 类型的资源：cpus 0 / memory 空或 0 = 不限；负数、无效写法与低于 docker 下限的内存报错。
func TestDockerTypeResources(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "provider.yaml")
	load := func(types string) (Provider, error) {
		require.NoError(t, os.WriteFile(path, []byte("url: http://127.0.0.1:7600\ntoken_file: /tmp/t\ndocker:\n  default_type: free\n  types:\n"+types), 0o600))
		return LoadProvider(path)
	}

	c, err := load("    free: {cpus: 0, memory: \"0\"}\n    bare: {}\n    half: {cpus: 0.5, memory: 1.5g}\n")
	require.NoError(t, err)
	assert.Equal(t, 0, c.Docker.Types["free"].MemoryMB())
	assert.Equal(t, 0, c.Docker.Types["bare"].MemoryMB(), "省略 memory 同样不限")
	assert.Equal(t, 1536, c.Docker.Types["half"].MemoryMB())

	// 与 docker CLI（go-units RAMInBytes）同一套写法，结果是整数字节数
	for mem, want := range map[string]int64{
		"512m": 512 << 20, "4G": 4 << 30, "4gb": 4 << 30, "4GiB": 4 << 30, "4 g": 4 << 30, "6mib": 6 << 20,
		"1t": 1 << 40, "8388608": 8 << 20, "8388608b": 8 << 20, "1.5g": 3 << 29, "0g": 0, "0.0": 0,
	} {
		got, err := DockerType{Memory: mem}.MemoryBytes()
		require.NoError(t, err, mem)
		assert.Equal(t, want, got, mem)
	}
	// 只有明确的 0 取消上限：0.5、1k 这类正数先比下限再取整，不会截成 0 变成不限；
	// docker 不认的写法（6mi、单独的 i、两个空格）在加载时就报错
	for mem, want := range map[string]string{
		"0.5": "至少为 6m", "1k": "至少为 6m", "5.9m": "至少为 6m", "1024": "至少为 6m",
		"6mi": "不是 docker 的内存写法", "6i": "不是 docker 的内存写法", "6  m": "不是 docker 的内存写法",
		"-1g": "不是 docker 的内存写法", "4x": "不是 docker 的内存写法",
	} {
		_, err := DockerType{Memory: mem}.MemoryBytes()
		assert.ErrorContains(t, err, want, mem)
	}

	for types, want := range map[string]string{
		"    free: {cpus: -1, memory: 4g}\n":     "docker.types.free.cpus -1 必须是非负数",
		"    free: {cpus: 1, memory: 4x}\n":      "docker.types.free.memory",
		"    free: {cpus: 1, memory: \"0.5\"}\n": "docker.types.free.memory: \"0.5\" 至少为 6m",
		"    free: {cpus: 1, memory: 6mi}\n":     "docker.types.free.memory",
	} {
		_, err = load(types)
		assert.ErrorContains(t, err, want, types)
	}
}

// M11a 审查修复：docker.pids_limit 的默认值（4096）、0 = 不限、负数报错。
func TestDockerPidsLimit(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "provider.yaml")
	load := func(extra string) (Provider, error) {
		require.NoError(t, os.WriteFile(path, []byte("url: http://127.0.0.1:7600\ntoken_file: /tmp/t\ndocker:\n  default_type: medium\n"+extra), 0o600))
		return LoadProvider(path)
	}

	c, err := load("")
	require.NoError(t, err)
	assert.Equal(t, DefaultPidsLimit, c.Docker.PidsLimit)
	assert.Equal(t, 4096, c.Docker.PidsLimit)

	c, err = load("  pids_limit: 0\n")
	require.NoError(t, err)
	assert.Equal(t, 0, c.Docker.PidsLimit, "显式 0 = 不限，不回填默认值")

	c, err = load("  pids_limit: 512\n")
	require.NoError(t, err)
	assert.Equal(t, 512, c.Docker.PidsLimit)

	_, err = load("  pids_limit: -1\n")
	assert.ErrorContains(t, err, "docker.pids_limit -1 不能为负")

	_, err = load("  pids_limit: many\n")
	assert.Error(t, err, "非整数报错")
}

// docker.pull_interval：缺省 1 小时、显式 0 = 不检查、负数报错。
func TestDockerPullInterval(t *testing.T) {
	path := filepath.Join(t.TempDir(), "provider.yaml")
	load := func(extra string) (Provider, error) {
		require.NoError(t, os.WriteFile(path, []byte("url: http://127.0.0.1:7600\ntoken_file: /tmp/t\ndocker:\n  default_type: medium\n"+extra), 0o600))
		return LoadProvider(path)
	}

	c, err := load("")
	require.NoError(t, err)
	assert.Equal(t, time.Hour, c.Docker.PullInterval.D())

	c, err = load("  pull_interval: 0s\n")
	require.NoError(t, err)
	assert.Zero(t, c.Docker.PullInterval.D(), "显式 0 不回填默认值")

	_, err = load("  pull_interval: -1m\n")
	assert.ErrorContains(t, err, "docker.pull_interval -1m0s 不能为负")
}

// M14：github 上游地址的默认值、校验与结尾斜杠处理。
func TestGitHubConfig(t *testing.T) {
	d := DefaultOrynd()
	assert.Equal(t, "https://api.github.com", d.GitHub.APIURL)
	assert.Equal(t, "https://github.com", d.GitHub.WebURL)

	base := func() Orynd {
		c := DefaultOrynd()
		c.PublicURL = "https://oryn.example.com"
		return c
	}
	for name, mod := range map[string]func(*Orynd){
		"api_url 为空":      func(c *Orynd) { c.GitHub.APIURL = "" },
		"api_url 非 http":  func(c *Orynd) { c.GitHub.APIURL = "ftp://x" },
		"web_url 无 host":  func(c *Orynd) { c.GitHub.WebURL = "https://" },
		"web_url 带 query": func(c *Orynd) { c.GitHub.WebURL = "https://github.com/?a=1" },
		"api_url 带片段":     func(c *Orynd) { c.GitHub.APIURL = "https://api.github.com#x" },
	} {
		c := base()
		mod(&c)
		assert.Error(t, c.Validate(), name)
	}

	dir := t.TempDir()
	path := filepath.Join(dir, "orynd.yaml")
	require.NoError(t, os.WriteFile(path, []byte("public_url: https://oryn.example.com\ndata_dir: data\ngithub:\n  api_url: http://127.0.0.1:7630/\n  web_url: http://127.0.0.1:7630//\n"), 0o600))
	c, err := LoadOrynd(path)
	require.NoError(t, err)
	assert.Equal(t, "http://127.0.0.1:7630", c.GitHub.APIURL)
	assert.Equal(t, "http://127.0.0.1:7630", c.GitHub.WebURL)
}

// M24 阶段 ②：repos 的缺省、校验与 git 路径处理。
func TestReposConfig(t *testing.T) {
	c := DefaultOrynd()
	c.PublicURL = "https://oryn.example.com"
	c.DataDir = "/srv/oryn"
	require.NoError(t, c.Validate())
	assert.Equal(t, "/srv/oryn/repos", c.ReposDir())
	for name, mod := range map[string]func(*Orynd){
		"max_mirror_gb 为负":    func(c *Orynd) { c.Repos.MaxMirrorGB = -1 },
		"min_free_gb 为负":      func(c *Orynd) { c.Repos.MinFreeGB = -1 },
		"max_lfs_cache_gb 为负": func(c *Orynd) { c.Repos.MaxLFSCacheGB = -1 },
	} {
		bad := c
		mod(&bad)
		assert.Error(t, bad.Validate(), name)
	}

	dir := t.TempDir()
	t.Chdir(dir)
	path := filepath.Join(dir, "orynd.yaml")
	require.NoError(t, os.WriteFile(path, []byte("public_url: https://oryn.example.com\ndata_dir: data\nrepos:\n  git: ./bin/git\n  max_mirror_gb: 7\n  max_lfs_cache_gb: 3\n"), 0o600))
	got, err := LoadOrynd(path)
	require.NoError(t, err)
	assert.Equal(t, filepath.Join(dir, "bin/git"), got.Repos.Git)
	assert.Equal(t, 7, got.Repos.MaxMirrorGB)
	assert.Equal(t, 3, got.Repos.MaxLFSCacheGB)

	require.NoError(t, os.WriteFile(path, []byte("public_url: https://oryn.example.com\ndata_dir: data\nrepos:\n  git: git\n"), 0o600))
	got, err = LoadOrynd(path)
	require.NoError(t, err)
	assert.Equal(t, "git", got.Repos.Git, "不带斜杠的名字按 PATH 查找")

	require.NoError(t, os.WriteFile(path, []byte("public_url: https://oryn.example.com\ndata_dir: data\nrepos:\n  max_mirror_gb: -1\n"), 0o600))
	_, err = LoadOrynd(path)
	assert.ErrorContains(t, err, "repos.max_mirror_gb 不能为负")

	require.NoError(t, os.WriteFile(path, []byte("public_url: https://oryn.example.com\ndata_dir: data\nrepos:\n  max_lfs_cache_gb: -1\n"), 0o600))
	_, err = LoadOrynd(path)
	assert.ErrorContains(t, err, "repos.max_lfs_cache_gb 不能为负")
}

// attachments.max_mb：缺省 1 GiB，取值 1–MaxAttachmentMB，YAML 覆盖生效。
func TestAttachmentsConfig(t *testing.T) {
	c := DefaultOrynd()
	c.PublicURL = "https://oryn.example.com"
	require.NoError(t, c.Validate())
	assert.Equal(t, int64(1<<30), c.Attachments.MaxBytes())
	for _, n := range []int{1, MaxAttachmentMB} {
		ok := c
		ok.Attachments.MaxMB = n
		assert.NoError(t, ok.Validate(), "max_mb %d", n)
	}
	for _, n := range []int{0, -1, MaxAttachmentMB + 1} {
		bad := c
		bad.Attachments.MaxMB = n
		assert.ErrorContains(t, bad.Validate(), "attachments.max_mb", "max_mb %d", n)
	}

	path := filepath.Join(t.TempDir(), "orynd.yaml")
	require.NoError(t, os.WriteFile(path, []byte("public_url: https://oryn.example.com\nattachments:\n  max_mb: 300\n"), 0o600))
	got, err := LoadOrynd(path)
	require.NoError(t, err)
	assert.Equal(t, int64(300<<20), got.Attachments.MaxBytes())
}

// M30：sandbox 的默认值与每条校验的错误文案。
func TestSandboxConfig(t *testing.T) {
	d := DefaultOrynd()
	assert.Equal(t, Sandbox{Enabled: true, MaxPerOrb: 2, MaxTotal: 8, Idle: Duration(30 * time.Minute),
		MaxLifetime: Duration(12 * time.Hour), DefaultBackend: "kvm"}, d.Sandbox)

	base := DefaultOrynd()
	base.PublicURL = "https://oryn.example.com"
	require.NoError(t, base.Validate())
	for want, mod := range map[string]func(*Sandbox){
		"sandbox.max_per_orb":     func(s *Sandbox) { s.MaxPerOrb = 0 },
		"sandbox.max_total":       func(s *Sandbox) { s.MaxTotal = 1 },
		"sandbox.idle":            func(s *Sandbox) { s.Idle = Duration(4 * time.Minute) },
		"sandbox.max_lifetime":    func(s *Sandbox) { s.MaxLifetime = Duration(73 * time.Hour) },
		"sandbox.default_backend": func(s *Sandbox) { s.DefaultBackend = "lxc" },
	} {
		c := base
		mod(&c.Sandbox)
		assert.ErrorContains(t, c.Validate(), want)
	}
	c := base
	c.Sandbox.Idle = Duration(4*time.Hour + time.Minute)
	assert.ErrorContains(t, c.Validate(), "sandbox.idle", "idle 上限 4h")
	c = base
	c.Sandbox.Idle, c.Sandbox.MaxLifetime = Duration(2*time.Hour), Duration(time.Hour)
	assert.ErrorContains(t, c.Validate(), "sandbox.max_lifetime", "max_lifetime 不能小于 idle")
	c = base
	c.Sandbox.MaxPerOrb, c.Sandbox.MaxTotal, c.Sandbox.Idle, c.Sandbox.MaxLifetime = 1, 1, Duration(5*time.Minute), Duration(72*time.Hour)
	assert.NoError(t, c.Validate(), "边界值合法")

	dir := t.TempDir()
	path := filepath.Join(dir, "orynd.yaml")
	require.NoError(t, os.WriteFile(path, []byte("public_url: https://oryn.example.com\ndata_dir: "+dir+
		"\nsandbox: {enabled: false, idle: 10m, default_backend: docker}\n"), 0o600))
	got, err := LoadOrynd(path)
	require.NoError(t, err)
	assert.False(t, got.Sandbox.Enabled)
	assert.Equal(t, 10*time.Minute, got.Sandbox.Idle.D())
	assert.Equal(t, "docker", got.Sandbox.DefaultBackend)
	assert.Equal(t, 2, got.Sandbox.MaxPerOrb, "未写的键保持默认")
}

// M50：antigravity 的默认值、每条校验的错误文案、边界值与目录解析。
func TestAntigravityConfig(t *testing.T) {
	d := DefaultOrynd()
	assert.Equal(t, Antigravity{MaxSessions: 6, IdleTimeout: Duration(5 * time.Minute), HoldLimit: Duration(150 * time.Second),
		SessionTTL: Duration(336 * time.Hour),
		AllowHosts: []string{"*.googleapis.com", "*.google.com", "antigravity.google", "*.antigravity.google"}}, d.Antigravity)
	d.DataDir = "/var/lib/oryn"
	assert.Equal(t, "/var/lib/oryn/antigravity", d.AntigravityDir())

	base := DefaultOrynd()
	base.PublicURL = "https://oryn.example.com"
	require.NoError(t, base.Validate())
	for want, mod := range map[string]func(*Antigravity){
		"antigravity.agy_path":         func(a *Antigravity) { a.AgyPath = "bin/agy" },
		"antigravity.user":             func(a *Antigravity) { a.User = "root" },
		"antigravity.max_sessions":     func(a *Antigravity) { a.MaxSessions = 0 },
		"antigravity.idle_timeout":     func(a *Antigravity) { a.IdleTimeout = Duration(30 * time.Second) },
		"antigravity.hold_limit":       func(a *Antigravity) { a.HoldLimit = Duration(171 * time.Second) },
		"antigravity.session_ttl":      func(a *Antigravity) { a.SessionTTL = Duration(30 * time.Minute) },
		"antigravity.allow_hosts 不能为空": func(a *Antigravity) { a.AllowHosts = nil },
		`"*.google.com:443"`:           func(a *Antigravity) { a.AllowHosts = []string{"*.google.com:443"} },
		`"Google.com"`:                 func(a *Antigravity) { a.AllowHosts = []string{"Google.com"} },
		`"*"`:                          func(a *Antigravity) { a.AllowHosts = []string{"*"} },
		`"8.8.8.8"`:                    func(a *Antigravity) { a.AllowHosts = []string{"8.8.8.8"} },
		`"a.*.google.com"`:             func(a *Antigravity) { a.AllowHosts = []string{"a.*.google.com"} },
		`"localhost"`:                  func(a *Antigravity) { a.AllowHosts = []string{"localhost"} },
	} {
		c := base
		c.Antigravity.AllowHosts = slices.Clone(base.Antigravity.AllowHosts)
		mod(&c.Antigravity)
		assert.ErrorContains(t, c.Validate(), want)
	}
	c := base
	c.Antigravity.HoldLimit = Duration(29 * time.Second)
	assert.ErrorContains(t, c.Validate(), "antigravity.hold_limit", "hold_limit 下限 30s")
	c = base
	c.Antigravity.HoldLimit, c.Antigravity.MaxSessions, c.Antigravity.SessionTTL = Duration(30*time.Second), 64, Duration(time.Hour)
	assert.NoError(t, c.Validate(), "边界值合法")
	c.Antigravity.HoldLimit = Duration(170 * time.Second)
	assert.NoError(t, c.Validate(), "hold_limit 上限 170s 合法")

	dir := t.TempDir()
	path := filepath.Join(dir, "orynd.yaml")
	require.NoError(t, os.WriteFile(path, []byte("public_url: https://oryn.example.com\ndata_dir: "+dir+
		"\nantigravity: {dir: agy-data, max_sessions: 2, allow_hosts: [cloudcode-pa.googleapis.com]}\n"), 0o600))
	got, err := LoadOrynd(path)
	require.NoError(t, err)
	wd, err := os.Getwd()
	require.NoError(t, err)
	assert.Equal(t, filepath.Join(wd, "agy-data"), got.AntigravityDir(), "相对的 dir 按工作目录转成绝对路径")
	assert.Equal(t, 2, got.Antigravity.MaxSessions)
	assert.Equal(t, []string{"cloudcode-pa.googleapis.com"}, got.Antigravity.AllowHosts, "写了 allow_hosts 就整体替换默认名单")
	assert.Equal(t, 150*time.Second, got.Antigravity.HoldLimit.D(), "未写的键保持默认")
}

// M36：browser_proxy 的默认值、每条校验的错误文案与边界值。
func TestBrowserProxyConfig(t *testing.T) {
	d := DefaultOrynd()
	assert.Equal(t, BrowserProxy{IPEchoURL: "https://www.cloudflare.com/cdn-cgi/trace", DialTimeout: Duration(15 * time.Second),
		MaxTunnelsPerOrb: 128, MaxTunnels: 1024, TunnelIdle: Duration(10 * time.Minute)}, d.BrowserProxy)

	base := DefaultOrynd()
	base.PublicURL = "https://oryn.example.com"
	require.NoError(t, base.Validate())
	for _, c := range []struct {
		want string
		mod  func(*BrowserProxy)
	}{
		{"browser_proxy.ip_echo_url", func(b *BrowserProxy) { b.IPEchoURL = "http://ip.example.com/" }},
		{"browser_proxy.ip_echo_url", func(b *BrowserProxy) { b.IPEchoURL = "https://u:p@ip.example.com/" }},
		{"browser_proxy.ip_echo_url", func(b *BrowserProxy) { b.IPEchoURL = "https://ip.example.com/#x" }},
		{"browser_proxy.ip_echo_url", func(b *BrowserProxy) { b.IPEchoURL = "https:///trace" }},
		{"browser_proxy.dial_timeout", func(b *BrowserProxy) { b.DialTimeout = Duration(999 * time.Millisecond) }},
		{"browser_proxy.dial_timeout", func(b *BrowserProxy) { b.DialTimeout = Duration(61 * time.Second) }},
		{"browser_proxy.max_tunnels_per_orb", func(b *BrowserProxy) { b.MaxTunnelsPerOrb = 98 }},
		{"browser_proxy.max_tunnels_per_orb", func(b *BrowserProxy) { b.MaxTunnelsPerOrb, b.MaxTunnels = 513, 1024 }},
		{"browser_proxy.max_tunnels", func(b *BrowserProxy) { b.MaxTunnels = 127 }},
		{"browser_proxy.max_tunnels", func(b *BrowserProxy) { b.MaxTunnels = 8193 }},
		{"browser_proxy.tunnel_idle", func(b *BrowserProxy) { b.TunnelIdle = Duration(59 * time.Second) }},
		{"browser_proxy.geoip_db", func(b *BrowserProxy) { b.GeoIPDB = "GeoLite2-City.mmdb" }},
	} {
		cfg := base
		c.mod(&cfg.BrowserProxy)
		assert.ErrorContains(t, cfg.Validate(), c.want, "%+v", cfg.BrowserProxy)
	}
	c := base
	c.BrowserProxy = BrowserProxy{IPEchoURL: "https://ip.example.com:8443/raw", DialTimeout: Duration(time.Second),
		MaxTunnelsPerOrb: 99, MaxTunnels: 99, TunnelIdle: Duration(time.Minute)}
	assert.NoError(t, c.Validate(), "下边界合法（每台 orb 不少于策略的 99 条）")
	c.BrowserProxy.DialTimeout, c.BrowserProxy.MaxTunnelsPerOrb, c.BrowserProxy.MaxTunnels = Duration(time.Minute), 512, 8192
	c.BrowserProxy.GeoIPDB = "/var/lib/oryn/GeoLite2-City.mmdb"
	assert.NoError(t, c.Validate(), "上边界合法")

	dir := t.TempDir()
	path := filepath.Join(dir, "orynd.yaml")
	require.NoError(t, os.WriteFile(path, []byte("public_url: https://oryn.example.com\ndata_dir: "+dir+
		"\nbrowser_proxy: {dial_timeout: 5s, max_tunnels: 2048, geoip_db: /var/lib/oryn/GeoLite2-City.mmdb}\n"), 0o600))
	got, err := LoadOrynd(path)
	require.NoError(t, err)
	assert.Equal(t, 5*time.Second, got.BrowserProxy.DialTimeout.D())
	assert.Equal(t, 2048, got.BrowserProxy.MaxTunnels)
	assert.Equal(t, "/var/lib/oryn/GeoLite2-City.mmdb", got.BrowserProxy.GeoIPDB)
	assert.Equal(t, 128, got.BrowserProxy.MaxTunnelsPerOrb, "未写的键保持默认")
}

// M38：access_tokens 的默认值、越界报错、边界值与文件加载。
func TestAccessTokensConfig(t *testing.T) {
	d := DefaultOrynd()
	assert.Equal(t, AccessTokens{Rate: AccessTokenRate{Burst: 60, PerMinute: 60}, ThreadsPerHour: 20}, d.AccessTokens)

	base := DefaultOrynd()
	base.PublicURL = "https://oryn.example.com"
	require.NoError(t, base.Validate())
	for _, c := range []struct {
		want string
		mod  func(*AccessTokens)
	}{
		{"access_tokens.rate.burst", func(a *AccessTokens) { a.Rate.Burst = 0 }},
		{"access_tokens.rate.burst", func(a *AccessTokens) { a.Rate.Burst = 1001 }},
		{"access_tokens.rate.per_minute", func(a *AccessTokens) { a.Rate.PerMinute = 0 }},
		{"access_tokens.rate.per_minute", func(a *AccessTokens) { a.Rate.PerMinute = 6001 }},
		{"access_tokens.threads_per_hour", func(a *AccessTokens) { a.ThreadsPerHour = 0 }},
		{"access_tokens.threads_per_hour", func(a *AccessTokens) { a.ThreadsPerHour = 501 }},
	} {
		cfg := base
		c.mod(&cfg.AccessTokens)
		assert.ErrorContains(t, cfg.Validate(), c.want, "%+v", cfg.AccessTokens)
	}
	c := base
	c.AccessTokens = AccessTokens{Rate: AccessTokenRate{Burst: 1, PerMinute: 1}, ThreadsPerHour: 1}
	assert.NoError(t, c.Validate(), "下边界合法")
	c.AccessTokens = AccessTokens{Rate: AccessTokenRate{Burst: 1000, PerMinute: 6000}, ThreadsPerHour: 500}
	assert.NoError(t, c.Validate(), "上边界合法")

	dir := t.TempDir()
	path := filepath.Join(dir, "orynd.yaml")
	require.NoError(t, os.WriteFile(path, []byte("public_url: https://oryn.example.com\ndata_dir: "+dir+
		"\naccess_tokens: {rate: {burst: 10}, threads_per_hour: 5}\n"), 0o600))
	got, err := LoadOrynd(path)
	require.NoError(t, err)
	assert.Equal(t, AccessTokens{Rate: AccessTokenRate{Burst: 10, PerMinute: 60}, ThreadsPerHour: 5}, got.AccessTokens, "未写的键保持默认")
}

// M32：artifacts.office 的三个地址（缺省、去结尾斜杠与校验）。
func TestArtifactsOfficeConfig(t *testing.T) {
	base := DefaultOrynd()
	base.PublicURL = "https://oryn.example.com/"
	require.NoError(t, base.Validate())
	assert.False(t, base.Artifacts.Office.Enabled())
	assert.Equal(t, "https://oryn.example.com", base.OfficeWOPIBase(), "wopi_base 缺省 public_url")
	for want, o := range map[string]ArtifactsOffice{
		"artifacts.office.url":                              {URL: "office.example.com"},
		"artifacts.office.url \"ftp":                        {URL: "ftp://office.example.com"},
		"artifacts.office.url \"https://o.example.com/cool": {URL: "https://o.example.com/cool"},
		"artifacts.office.internal_url":                     {URL: "https://o.example.com", InternalURL: "http://coolwsd:9980?x=1"},
		"artifacts.office.wopi_base":                        {URL: "https://o.example.com", WOPIBase: "https://user@oryn.example.com"},
		"需要同时配置 artifacts.office.url":                       {InternalURL: "http://coolwsd:9980"},
	} {
		c := base
		c.Artifacts.Office = o
		assert.ErrorContains(t, c.Validate(), want)
	}

	dir := t.TempDir()
	path := filepath.Join(dir, "orynd.yaml")
	require.NoError(t, os.WriteFile(path, []byte("public_url: https://oryn.example.com\ndata_dir: "+dir+
		"\nartifacts: {office: {url: \"https://office.example.com/\", internal_url: \"http://127.0.0.1:9980\", wopi_base: \"http://172.17.0.1:7600/\"}}\n"), 0o600))
	got, err := LoadOrynd(path)
	require.NoError(t, err)
	o := got.Artifacts.Office
	assert.True(t, o.Enabled())
	assert.Equal(t, "https://office.example.com", o.URL)
	assert.Equal(t, "http://127.0.0.1:9980", o.Internal())
	assert.Equal(t, "http://172.17.0.1:7600", got.OfficeWOPIBase())
	o.InternalURL = ""
	assert.Equal(t, "https://office.example.com", o.Internal(), "internal_url 缺省同 url")
}

// M30：provider.yaml 的 docker.sandbox / firecracker.sandbox。
func TestProviderSandboxConfig(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "provider.yaml")
	load := func(body string) (Provider, error) {
		require.NoError(t, os.WriteFile(path, []byte("url: http://127.0.0.1:7600\ntoken_file: /tmp/t\n"+body), 0o600))
		return LoadProvider(path)
	}

	c, err := load("")
	require.NoError(t, err)
	assert.False(t, c.Docker.Sandbox.Enabled, "provider 默认不开启沙箱")
	assert.Equal(t, DefaultSandboxSocketDir, c.Docker.Sandbox.SocketDir)
	assert.False(t, c.Firecracker.Sandbox.Enabled)

	c, err = load("docker:\n  sandbox: {enabled: true, network: oryn-sbx, dns: [1.1.1.1, '2606:4700::1111']}\n")
	require.NoError(t, err)
	assert.Equal(t, DockerSandbox{Enabled: true, Network: "oryn-sbx", DNS: []string{"1.1.1.1", "2606:4700::1111"}, SocketDir: DefaultSandboxSocketDir}, c.Docker.Sandbox)

	for body, want := range map[string]string{
		"docker:\n  sandbox: {enabled: true}\n":                                     "docker.sandbox.network",
		"docker:\n  sandbox: {enabled: true, network: n, socket_dir: run/sbx}\n":    "docker.sandbox.socket_dir",
		"docker:\n  sandbox: {enabled: true, network: n, dns: [dns.example.com]}\n": "docker.sandbox.dns",
		"docker:\n  sandbox: {enabled: true, network: n, extra: 1}\n":               "extra",
	} {
		_, err = load(body)
		assert.ErrorContains(t, err, want, body)
	}
	_, err = load("docker:\n  sandbox: {enabled: false, socket_dir: relative}\n")
	assert.NoError(t, err, "未开启时不校验")

	c, err = load("driver: process\ndocker:\n  sandbox: {enabled: true}\nfirecracker:\n  sandbox: {enabled: true}\n")
	require.NoError(t, err, "docker.sandbox 只在 driver=docker 时校验")
	assert.True(t, c.Firecracker.Sandbox.Enabled)
}

func TestValidateOps(t *testing.T) {
	base := DefaultOrynd() // 没有 public_url：完整校验不过，运维参数校验应通过
	require.NoError(t, base.ValidateOps())
	require.Error(t, base.Validate())

	cases := map[string]func(c *Orynd){
		"idle 为 0":             func(c *Orynd) { c.Idle.AgentIdle = 0 },
		"保留期 1h":               func(c *Orynd) { c.Stats.Retention.Samples = Duration(time.Hour) },
		"单个快照大于总量":             func(c *Orynd) { c.Snapshots.MaxSnapshotGB = c.Snapshots.MaxTotalGB + 1 },
		"repos.max_mirror 为负":  func(c *Orynd) { c.Repos.MaxMirrorGB = -1 },
		"repos.min_free 为负":    func(c *Orynd) { c.Repos.MinFreeGB = -1 },
		"repos.max_lfs 为负":     func(c *Orynd) { c.Repos.MaxLFSCacheGB = -1 },
		"reclaim_after 为负":     func(c *Orynd) { c.Workspace.ReclaimAfter = -1 },
		"reclaim_notice 为负":    func(c *Orynd) { c.Workspace.ReclaimNotice = -1 },
		"archive_retention 为负": func(c *Orynd) { c.Workspace.ArchiveRetention = -1 },
		"archive_max 为负":       func(c *Orynd) { c.Workspace.ArchiveMaxTotalGB = -1 },
		"notice 等于 reclaim":    func(c *Orynd) { c.Workspace.ReclaimNotice = c.Workspace.ReclaimAfter },
	}
	for name, mut := range cases {
		t.Run(name, func(t *testing.T) {
			c := DefaultOrynd()
			mut(&c)
			assert.Error(t, c.ValidateOps())
		})
	}
}

// M39：workspace 段的默认值、0 的含义与 reclaim_notice < reclaim_after 的校验。
func TestWorkspaceConfig(t *testing.T) {
	d := DefaultOrynd()
	assert.Equal(t, Workspace{ReclaimAfter: Duration(168 * time.Hour), ReclaimNotice: Duration(72 * time.Hour), ArchiveMaxTotalGB: 200}, d.Workspace)
	assert.Equal(t, int64(200)<<30, d.Workspace.ArchiveMaxTotalBytes())

	c := DefaultOrynd()
	c.Workspace = Workspace{}
	assert.NoError(t, c.ValidateOps(), "0 = 永不回收 / 不提示 / 跟随线程 / 不限")
	c.Workspace.ReclaimNotice = Duration(1000 * time.Hour)
	assert.NoError(t, c.ValidateOps(), "reclaim_after 为 0 时不校验 reclaim_notice")
	c.Workspace.ReclaimAfter = Duration(1000 * time.Hour)
	assert.ErrorContains(t, c.ValidateOps(), "workspace.reclaim_notice 1000h0m0s 必须小于 workspace.reclaim_after")
	c.Workspace.ReclaimAfter = Duration(1001 * time.Hour)
	assert.NoError(t, c.ValidateOps())

	dir := t.TempDir()
	path := filepath.Join(dir, "orynd.yaml")
	require.NoError(t, os.WriteFile(path, []byte("public_url: https://oryn.example.com\ndata_dir: "+dir+
		"\nworkspace: {reclaim_after: \"0\", archive_retention: 720h, archive_max_total_gb: 0}\n"), 0o600))
	got, err := LoadOrynd(path)
	require.NoError(t, err)
	assert.Equal(t, Workspace{ReclaimNotice: Duration(72 * time.Hour), ArchiveRetention: Duration(720 * time.Hour)}, got.Workspace, "未写的键保持默认")

	require.NoError(t, os.WriteFile(path, []byte("public_url: https://oryn.example.com\ndata_dir: "+dir+
		"\nworkspace: {reclaim_after: 48h, reclaim_notice: 48h}\n"), 0o600))
	_, err = LoadOrynd(path)
	assert.ErrorContains(t, err, "workspace.reclaim_notice")
}

// M37：swap 的默认值（24h / 2h / 5m）、0 的含义与校验。
func TestSwapConfig(t *testing.T) {
	d := DefaultOrynd()
	assert.Equal(t, Swap{RetainOld: Duration(24 * time.Hour), QuiesceTimeout: Duration(2 * time.Hour), ProbeTimeout: Duration(5 * time.Minute)}, d.Swap)

	base := DefaultOrynd()
	base.PublicURL = "https://oryn.example.com"
	require.NoError(t, base.Validate())
	c := base
	c.Swap.RetainOld, c.Swap.QuiesceTimeout = 0, 0
	assert.NoError(t, c.Validate(), "0 = 不保留 / 不限")
	for want, s := range map[string]Swap{
		"swap.retain_old":      {RetainOld: Duration(-time.Second), ProbeTimeout: Duration(time.Minute)},
		"swap.quiesce_timeout": {QuiesceTimeout: Duration(-time.Second), ProbeTimeout: Duration(time.Minute)},
		"swap.probe_timeout":   {},
	} {
		c := base
		c.Swap = s
		assert.ErrorContains(t, c.Validate(), want)
	}

	dir := t.TempDir()
	path := filepath.Join(dir, "orynd.yaml")
	require.NoError(t, os.WriteFile(path, []byte("public_url: https://oryn.example.com\ndata_dir: "+dir+
		"\nswap: {retain_old: 0s, probe_timeout: 90s}\n"), 0o600))
	got, err := LoadOrynd(path)
	require.NoError(t, err)
	assert.Zero(t, got.Swap.RetainOld)
	assert.Equal(t, 90*time.Second, got.Swap.ProbeTimeout.D())
	assert.Equal(t, 2*time.Hour, got.Swap.QuiesceTimeout.D(), "未写的键保持默认")
}
