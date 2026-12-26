package store

import (
	"context"
	"database/sql"
	"io/fs"
	"testing"

	"github.com/pressly/goose/v3"
	"github.com/pressly/goose/v3/database"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/store/db"
)

// m45Orbs 建一个 provider 与给定 id 的 orb（ready）。
func m45Orbs(ctx context.Context, t *testing.T, q *db.Queries, ids ...string) {
	t.Helper()
	require.NoError(t, q.CreateProvider(ctx, db.CreateProviderParams{ID: "prov_1", Name: "p", TokenHash: "h", CreatedAt: 1}))
	for _, id := range ids {
		require.NoError(t, q.CreateOrb(ctx, db.CreateOrbParams{
			ID: id, ProviderID: "prov_1", Type: "small", Cpus: 1, MemoryMb: 1, Image: "img", State: "ready",
			StateChangedAt: 1, TokenHash: "t-" + id, CreatedAt: 1,
		}))
	}
}

// TestM45MigrationBackfillAndReplay 覆盖 0107：现有桌面行与租约持有者回填 main、其余列原样保留；唯一索引按屏；
// Down 只保留 main 行并释放别的屏的租约、结构退回 0106；再 Up 可重放。
func TestM45MigrationBackfillAndReplay(t *testing.T) {
	ctx := context.Background()
	s := openTemp(t, t.TempDir())
	sub, err := fs.Sub(migrationsFS, "migrations")
	require.NoError(t, err)
	p, err := goose.NewProvider(database.DialectSQLite3, s.DB, sub)
	require.NoError(t, err)
	exec := func(q string, args ...any) error {
		_, err := s.DB.ExecContext(ctx, q, args...)
		return err
	}
	count := func(q string) int { return queryInt(ctx, t, s, q) }
	cols := func(table, col string) int {
		return queryInt(ctx, t, s, `SELECT COUNT(*) FROM pragma_table_info(?) WHERE name = ?`, table, col)
	}
	const orbA, orbB = "orb-a", "orb-b"

	m45Orbs(ctx, t, s.Q, orbA, orbB) // 建环境的语句按最新的表结构写，先建再退
	downTo(ctx, t, p, 106)
	for _, q := range []string{
		`INSERT INTO browser_profiles (id, name, holder_orb_id, held_at, fence, created_at, updated_at)
			VALUES ('bpf_1', 'one', 'orb-a', 5, 3, 1, 1), ('bpf_2', 'two', NULL, NULL, 0, 1, 1), ('bpf_3', 'three', NULL, NULL, 0, 1, 1)`,
		`INSERT INTO orb_desktops (orb_id, profile_id, profile_mode, fence, local_rev, reported, display_ready, browser, dirty,
			updated_at, control, apps, windows, proxy_override, proxy_state)
			VALUES ('orb-a', 'bpf_1', 'exclusive', 3, 7, 1, 1, 'running', 1, 9, '{"state":"idle"}', '[]', '[]', '', '{"s":1}'),
			       ('orb-b', 'bpf_1', 'readonly', 0, -1, 0, 0, 'stopped', 0, 9, NULL, NULL, NULL, NULL, NULL)`,
	} {
		require.NoError(t, exec(q))
	}

	_, err = p.UpTo(ctx, 107)
	require.NoError(t, err)
	assert.Equal(t, 2, count(`SELECT COUNT(*) FROM orb_desktops WHERE screen = 'main' AND state = 'ready' AND last_active_at IS NULL`),
		"现有行归 main，state 缺省 ready")
	assert.Equal(t, 1, count(`SELECT COUNT(*) FROM orb_desktops WHERE orb_id = 'orb-a' AND profile_id = 'bpf_1' AND fence = 3
		AND local_rev = 7 AND reported = 1 AND browser = 'running' AND dirty = 1 AND updated_at = 9 AND control = '{"state":"idle"}'
		AND apps = '[]' AND windows = '[]' AND proxy_override = '' AND proxy_state = '{"s":1}'`), "其余列原样保留")
	assert.Equal(t, 1, count(`SELECT COUNT(*) FROM browser_profiles WHERE id = 'bpf_1' AND holder_orb_id = 'orb-a'
		AND holder_screen = 'main' AND held_at = 5 AND fence = 3`), "现有持有者回填 main")
	assert.Equal(t, 2, count(`SELECT COUNT(*) FROM browser_profiles WHERE holder_orb_id IS NULL AND holder_screen IS NULL`))
	assert.Equal(t, 1, count(`SELECT COUNT(*) FROM sqlite_master WHERE name = 'browser_profiles_holder'
		AND sql LIKE '%(holder_orb_id, holder_screen)%'`))
	assert.Equal(t, 1, count(`SELECT COUNT(*) FROM sqlite_master WHERE name = 'orb_desktops_profile'`))

	// 唯一索引按屏：同一 orb 的另一块屏可以再持有一个 Profile，同一块屏不能持有两个
	fence, err := s.Q.AcquireBrowserProfile(ctx, db.AcquireBrowserProfileParams{ID: "bpf_2", OrbID: orbA, Screen: "b1", Now: 10})
	require.NoError(t, err)
	assert.EqualValues(t, 1, fence)
	_, err = s.Q.AcquireBrowserProfile(ctx, db.AcquireBrowserProfileParams{ID: "bpf_3", OrbID: orbA, Screen: "b1", Now: 11})
	assert.Error(t, err, "同一块屏不能独占两个 Profile")
	_, err = s.Q.AcquireBrowserProfile(ctx, db.AcquireBrowserProfileParams{ID: "bpf_3", OrbID: orbA, Screen: "b2", Now: 11})
	require.NoError(t, err)
	require.NoError(t, s.Q.UpsertOrbDesktopProfile(ctx, db.UpsertOrbDesktopProfileParams{
		OrbID: orbA, Screen: "b1", ProfileID: new("bpf_2"), ProfileMode: "exclusive", Now: 12,
	}))
	assert.Error(t, exec(`INSERT INTO orb_desktops (orb_id, screen, updated_at) VALUES ('orb-a', 'b1', 1)`), "主键 (orb_id, screen)")

	// Down：非 main 的行删除、租约释放（fence 保留）；main 的持有者与镜像不动
	downTo(ctx, t, p, 106)
	assert.Zero(t, cols("orb_desktops", "screen"))
	assert.Zero(t, cols("orb_desktops", "state"))
	assert.Zero(t, cols("orb_desktops", "last_active_at"))
	assert.Zero(t, cols("browser_profiles", "holder_screen"))
	assert.Equal(t, 2, count(`SELECT COUNT(*) FROM orb_desktops`))
	assert.Equal(t, 1, count(`SELECT COUNT(*) FROM orb_desktops WHERE orb_id = 'orb-a' AND profile_id = 'bpf_1' AND fence = 3
		AND local_rev = 7 AND proxy_state = '{"s":1}'`))
	assert.Equal(t, 1, count(`SELECT COUNT(*) FROM browser_profiles WHERE id = 'bpf_1' AND holder_orb_id = 'orb-a' AND held_at = 5`))
	assert.Equal(t, 2, count(`SELECT COUNT(*) FROM browser_profiles WHERE id IN ('bpf_2', 'bpf_3') AND holder_orb_id IS NULL
		AND held_at IS NULL AND fence = 1`), "别的屏的租约释放，fence 保留")
	assert.Zero(t, count(`SELECT COUNT(*) FROM sqlite_master WHERE name = 'browser_profiles_holder_screen_clear'`))
	assert.Equal(t, 1, count(`SELECT COUNT(*) FROM sqlite_master WHERE name = 'browser_profiles_holder' AND sql LIKE '%(holder_orb_id)%'`))
	assert.Equal(t, 1, count(`SELECT COUNT(*) FROM sqlite_master WHERE name = 'orb_desktops_profile'`))
	assert.Error(t, exec(`INSERT INTO orb_desktops (orb_id, updated_at) VALUES ('orb-a', 1)`), "主键退回 orb_id")
	assert.Error(t, exec(`UPDATE browser_profiles SET holder_orb_id = 'orb-a' WHERE id = 'bpf_2'`), "旧索引：一台 orb 至多持有一个")

	// 再 Up 可重放
	_, err = p.UpTo(ctx, latestVersion(t, p))
	require.NoError(t, err)
	assert.Equal(t, 2, count(`SELECT COUNT(*) FROM orb_desktops WHERE screen = 'main'`))
	assert.Equal(t, 1, count(`SELECT COUNT(*) FROM browser_profiles WHERE holder_screen = 'main' AND holder_orb_id = 'orb-a'`))
}

// TestM45ScreenQueries 覆盖按屏的桌面镜像与租约查询：屏幕 id 约束、按屏读写、取得 / 接管 / 保存 / 释放带屏、
// 空闲屏列表、orb 删除时持有屏随外键一起清空。
func TestM45ScreenQueries(t *testing.T) {
	ctx := context.Background()
	s := openTemp(t, t.TempDir())
	q := s.Q
	const orbA, orbB, pid = "orb-a", "orb-b", "bpf_1"
	m45Orbs(ctx, t, q, orbA, orbB)
	require.NoError(t, q.CreateBrowserProfile(ctx, db.CreateBrowserProfileParams{ID: pid, Name: "work", Now: 1}))

	bind := func(orb, screen string, mode string) error {
		return q.UpsertOrbDesktopProfile(ctx, db.UpsertOrbDesktopProfileParams{
			OrbID: orb, Screen: screen, ProfileID: new(pid), ProfileMode: mode, Now: 1,
		})
	}
	for _, bad := range []string{"", "Main", "a-b", "abcdefghijklmnopq"} {
		assert.Error(t, bind(orbA, bad, "exclusive"), "屏幕 id %q 不合法", bad)
		_, err := q.AcquireBrowserProfile(ctx, db.AcquireBrowserProfileParams{ID: pid, OrbID: orbA, Screen: bad, Now: 1})
		assert.Error(t, err, "持有屏 %q 不合法", bad)
	}
	require.NoError(t, bind(orbA, "zz", "readonly"))
	require.NoError(t, bind(orbA, "main", "exclusive"))
	require.NoError(t, bind(orbA, "b1", "exclusive"))
	require.NoError(t, bind(orbB, "main", "readonly"))

	rows, err := q.ListOrbDesktops(ctx, orbA)
	require.NoError(t, err)
	var screens []string
	for _, r := range rows {
		screens = append(screens, r.Screen)
	}
	assert.Equal(t, []string{"main", "b1", "zz"}, screens, "main 在前，其余按 id")
	bound, err := q.ListOrbDesktopsByProfile(ctx, pid)
	require.NoError(t, err)
	assert.Equal(t, []string{orbA, orbB}, bound, "按 orb 去重")
	readers, err := q.ListBrowserProfileReaders(ctx, new(pid))
	require.NoError(t, err)
	require.Len(t, readers, 2)
	assert.Equal(t, "zz", readers[0].Screen)
	assert.Equal(t, "main", readers[1].Screen)

	// 租约按屏：同 orb 的另一块屏也拿不到；同一块屏幂等
	fence, err := q.AcquireBrowserProfile(ctx, db.AcquireBrowserProfileParams{ID: pid, OrbID: orbA, Screen: "main", Now: 10})
	require.NoError(t, err)
	assert.EqualValues(t, 1, fence)
	_, err = q.AcquireBrowserProfile(ctx, db.AcquireBrowserProfileParams{ID: pid, OrbID: orbA, Screen: "b1", Now: 11})
	assert.ErrorIs(t, err, sql.ErrNoRows, "同 orb 的另一块屏")
	fence, err = q.AcquireBrowserProfile(ctx, db.AcquireBrowserProfileParams{ID: pid, OrbID: orbA, Screen: "main", Now: 12})
	require.NoError(t, err)
	assert.EqualValues(t, 1, fence)
	_, err = q.GetBrowserProfileByHolder(ctx, db.GetBrowserProfileByHolderParams{OrbID: orbA, Screen: "b1"})
	assert.ErrorIs(t, err, sql.ErrNoRows)
	held, err := q.GetBrowserProfileByHolder(ctx, db.GetBrowserProfileByHolderParams{OrbID: orbA, Screen: "main"})
	require.NoError(t, err)
	assert.EqualValues(t, 10, *held.HeldAt)

	// 保存与站点数只认持有的那块屏
	_, err = q.SaveBrowserProfileRevision(ctx, db.SaveBrowserProfileRevisionParams{ID: pid, OrbID: orbA, Screen: "b1", Fence: 1, ContentSha256: "x", Now: 13})
	assert.ErrorIs(t, err, sql.ErrNoRows)
	n, err := q.SetBrowserProfileSiteCount(ctx, db.SetBrowserProfileSiteCountParams{SiteCount: new(int64(2)), ID: pid, OrbID: orbA, Screen: "b1", Fence: 1})
	require.NoError(t, err)
	assert.Zero(t, n)
	rev, err := q.SaveBrowserProfileRevision(ctx, db.SaveBrowserProfileRevisionParams{ID: pid, OrbID: orbA, Screen: "main", Fence: 1, ContentSha256: "x", Now: 13})
	require.NoError(t, err)
	assert.EqualValues(t, 1, rev)

	// 接管到同 orb 的另一块屏；原屏降级为只读
	fence, err = q.StealBrowserProfile(ctx, db.StealBrowserProfileParams{ID: pid, OrbID: orbA, Screen: "b1", ExpectedFence: 1, Now: 20})
	require.NoError(t, err)
	assert.EqualValues(t, 2, fence)
	n, err = q.DemoteOrbDesktopReadonly(ctx, db.DemoteOrbDesktopReadonlyParams{OrbID: orbA, Screen: "main", ProfileID: pid, Now: 20})
	require.NoError(t, err)
	assert.EqualValues(t, 1, n)
	d, err := q.GetOrbDesktop(ctx, db.GetOrbDesktopParams{OrbID: orbA, Screen: "b1"})
	require.NoError(t, err)
	assert.Equal(t, "exclusive", d.ProfileMode, "只降级指定的屏")
	held, err = q.GetBrowserProfileByHolder(ctx, db.GetBrowserProfileByHolderParams{OrbID: orbA, Screen: "b1"})
	require.NoError(t, err)
	assert.Equal(t, pid, held.ID)

	// 按屏释放只放那块屏；按 orb 释放放全部屏
	n, err = q.ReleaseBrowserProfileByScreen(ctx, db.ReleaseBrowserProfileByScreenParams{OrbID: orbA, Screen: "main"})
	require.NoError(t, err)
	assert.Zero(t, n)
	n, err = q.ReleaseBrowserProfileByScreen(ctx, db.ReleaseBrowserProfileByScreenParams{OrbID: orbA, Screen: "b1"})
	require.NoError(t, err)
	assert.EqualValues(t, 1, n)
	p, err := q.GetBrowserProfile(ctx, pid)
	require.NoError(t, err)
	assert.Nil(t, p.HolderOrbID)
	assert.Nil(t, p.HolderScreen)
	_, err = q.AcquireBrowserProfile(ctx, db.AcquireBrowserProfileParams{ID: pid, OrbID: orbA, Screen: "zz", Now: 30})
	require.NoError(t, err)
	n, err = q.ReleaseBrowserProfileByOrb(ctx, orbA)
	require.NoError(t, err)
	assert.EqualValues(t, 1, n)

	// 屏幕状态与空闲列表：非 main、ready、last_active_at 早于界限、orb 在 ready
	up := func(orb, screen string) {
		t.Helper()
		require.NoError(t, q.UpsertOrbDesktopState(ctx, db.UpsertOrbDesktopStateParams{OrbID: orb, Screen: screen, DisplayReady: 1, Browser: "running", Now: 40}))
	}
	act := func(orb, screen, state string, at *int64) {
		t.Helper()
		n, err := q.SetOrbDesktopActivity(ctx, db.SetOrbDesktopActivityParams{OrbID: orb, Screen: screen, State: state, LastActiveAt: at})
		require.NoError(t, err)
		require.EqualValues(t, 1, n)
	}
	up(orbA, "main")
	up(orbA, "b1")
	up(orbA, "zz")
	up(orbA, "c3")
	up(orbB, "b9")
	up(orbB, "b8")
	act(orbA, "main", "ready", new(int64(1)))
	act(orbA, "b1", "ready", new(int64(100)))
	act(orbA, "zz", "parked", new(int64(1)))
	act(orbB, "b9", "ready", new(int64(50)))
	act(orbB, "b8", "ready", new(int64(500)))
	_, err = q.SetOrbDesktopActivity(ctx, db.SetOrbDesktopActivityParams{OrbID: orbA, Screen: "c3", State: "asleep"})
	assert.Error(t, err, "state 只有四个取值")
	act(orbA, "b1", "ready", nil)
	up(orbA, "b1")
	d, err = q.GetOrbDesktop(ctx, db.GetOrbDesktopParams{OrbID: orbA, Screen: "b1"})
	require.NoError(t, err)
	assert.EqualValues(t, 100, *d.LastActiveAt, "NULL 保留原值；镜像 upsert 不动 state / last_active_at")
	d, err = q.GetOrbDesktop(ctx, db.GetOrbDesktopParams{OrbID: orbA, Screen: "zz"})
	require.NoError(t, err)
	assert.Equal(t, "parked", d.State)

	idle, err := q.ListIdleOrbScreens(ctx, 200)
	require.NoError(t, err)
	require.Len(t, idle, 2, "main、parked、未上报（c3）与较新的（b8）不列")
	assert.Equal(t, db.ListIdleOrbScreensRow{OrbID: orbB, Screen: "b9", LastActiveAt: new(int64(50))}, idle[0])
	assert.Equal(t, db.ListIdleOrbScreensRow{OrbID: orbA, Screen: "b1", LastActiveAt: new(int64(100))}, idle[1])
	require.NoError(t, q.SetOrbState(ctx, db.SetOrbStateParams{ID: orbB, State: "frozen", StateChangedAt: 60}))
	idle, err = q.ListIdleOrbScreens(ctx, 200)
	require.NoError(t, err)
	require.Len(t, idle, 1, "orb 不在 ready 不列")

	// orb 删除：桌面行级联删除，持有屏随 holder_orb_id 一起清空
	_, err = q.AcquireBrowserProfile(ctx, db.AcquireBrowserProfileParams{ID: pid, OrbID: orbA, Screen: "b1", Now: 70})
	require.NoError(t, err)
	_, err = s.DB.ExecContext(ctx, `DELETE FROM orbs WHERE id = ?`, orbA)
	require.NoError(t, err)
	p, err = q.GetBrowserProfile(ctx, pid)
	require.NoError(t, err)
	assert.Nil(t, p.HolderOrbID)
	assert.Nil(t, p.HolderScreen)
	rows, err = q.ListOrbDesktops(ctx, orbA)
	require.NoError(t, err)
	assert.Empty(t, rows)
	require.NoError(t, q.DeleteOrbDesktop(ctx, orbB))
	rows, err = q.ListOrbDesktops(ctx, orbB)
	require.NoError(t, err)
	assert.Empty(t, rows, "DeleteOrbDesktop 删掉这台 orb 的全部屏")
}
