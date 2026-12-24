package cfgkeep

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/secrets"
	"github.com/Lynricsy/Oryn/internal/store/db"
	"github.com/Lynricsy/Oryn/internal/store/storetest"
)

const (
	thrA = "T-00000000-0000-7000-8000-00000000000a"
	thrB = "T-00000000-0000-7000-8000-00000000000b"

	known        = "registered-value-0123" // 密钥库里登记过的
	handwritten1 = "my own passphrase 42"  // 用户手写、Oryn 不认识的
)

// fakeSecrets 是真的密钥集合，可以让它读失败。
type fakeSecrets struct {
	*secrets.Known
	err error
}

func (f *fakeSecrets) Load(ctx context.Context) (*secrets.KnownSet, error) {
	if f.err != nil {
		return nil, f.err
	}
	return f.Known.Load(ctx)
}

type env struct {
	*Service
	t       *testing.T
	dir     string
	secrets *fakeSecrets
	vault   *secrets.Vault
	changed int
}

func newEnv(t *testing.T) *env {
	t.Helper()
	e := &env{t: t, dir: t.TempDir(), secrets: &fakeSecrets{}}
	st := storetest.Open(t, t.Context(), e.dir)
	t.Cleanup(func() { _ = st.Close() })
	box, err := secrets.New(bytes.Repeat([]byte{7}, 32))
	require.NoError(t, err)
	master := bytes.Repeat([]byte{8}, 32)
	e.secrets.Known, e.vault = secrets.NewKnown(st, box, master), secrets.NewVault(st, box)
	_, err = e.vault.Put(t.Context(), "model/a", "proxy", known, nil)
	require.NoError(t, err)
	e.Service = New(Config{Box: box, Secrets: e.secrets, Changed: func(context.Context, string) { e.changed++ }}, st)
	e.exec(`INSERT INTO providers (id, name, token_hash, created_at) VALUES ('local', 'local', 'h', 1)`)
	for _, o := range []string{"orb-1", "orb-2", "orb-pool"} {
		require.NoError(t, st.Q.CreateOrb(t.Context(), db.CreateOrbParams{ID: o, TokenHash: o, Type: "small", State: "ready", CreatedAt: 1, ProviderID: "local"}))
	}
	for _, id := range []string{thrA, thrB} {
		e.exec(`INSERT INTO threads (id, orb_id, title_source, state, state_changed_at, session_dir, created_at, updated_at, kind)
			VALUES (?, 'orb-1', 'auto', 'idle', 0, '/a', 1, 1, 'work')`, id)
	}
	return e
}

func (e *env) exec(q string, args ...any) {
	e.t.Helper()
	_, err := e.st.DB.ExecContext(context.Background(), q, args...)
	require.NoError(e.t, err)
}

func modified(path, content, used string) apigen.LinkCtlConfigKeepFile {
	return apigen.LinkCtlConfigKeepFile{Path: path, Kind: apigen.ConfigCopyModified, ContentB64: new(b64(content)), UsedB64: new(b64(used))}
}

func b64(s string) string { return base64.StdEncoding.EncodeToString([]byte(s)) }

func (e *env) keep(orb string, files ...apigen.LinkCtlConfigKeepFile) apigen.LinkCtlConfigKeepResult {
	e.t.Helper()
	raw, _ := json.Marshal(apigen.LinkCtlConfigKeepParams{First: new(true), Files: files})
	res, err := e.OnKeep(e.t.Context(), orb, raw)
	require.NoError(e.t, err)
	return res.(apigen.LinkCtlConfigKeepResult)
}

func (e *env) list(id string) apigen.ConfigCopyList {
	e.t.Helper()
	th, err := e.st.Reader().GetThread(e.t.Context(), id)
	require.NoError(e.t, err)
	out, err := e.List(e.t.Context(), th)
	require.NoError(e.t, err)
	return out
}

// 同一台 orb 的线程都看得到；同样的内容再报一次不多存、不重新提示；看过之后都不再提示；最后一个线程删除后留底一并删掉。
func TestKeepOncePerContent(t *testing.T) {
	e := newEnv(t)
	res := e.keep("orb-1", modified("config.yml", "a: 2", "a: 3"))
	require.NotNil(t, res.Files[0].Sha256)
	a, b := e.list(thrA).Copies, e.list(thrB).Copies
	require.Len(t, a, 1)
	assert.Equal(t, a, b)
	assert.False(t, a[0].Seen)
	assert.Equal(t, apigen.ConfigCopyReplaced, a[0].Outcome)

	require.NoError(t, e.MarkSeen(t.Context(), thrB))
	n := e.changed
	e.keep("orb-1", modified("config.yml", "a: 2", "a: 4"))
	a = e.list(thrA).Copies
	require.Len(t, a, 1)
	assert.True(t, a[0].Seen)
	assert.Equal(t, n, e.changed)
	c, err := e.Content(t.Context(), thrA, a[0].ID)
	require.NoError(t, err)
	assert.Equal(t, "@@ -1 +1 @@\n-a: 4\n+a: 2\n", *c.Patch, "差异对着最近一次换成的版本")

	e.keep("orb-1", modified("config.yml", "a: 9", "a: 4"))
	assert.Len(t, e.list(thrA).Copies, 2, "又改成别的内容：再留一份")

	e.exec(`DELETE FROM threads WHERE id = ?`, thrA)
	assert.Len(t, e.list(thrB).Copies, 2)
	e.exec(`DELETE FROM threads WHERE id = ?`, thrB)
	var left int
	require.NoError(t, e.st.DB.QueryRow(`SELECT count(*) FROM config_copies`).Scan(&left))
	assert.Zero(t, left)
}

// 更换环境：新 orb 在线程改绑之前就写配置，留底归到正在搬过去的线程；没有线程的 orb 不留。
func TestKeepDuringSwap(t *testing.T) {
	e := newEnv(t)
	res := e.keep("orb-pool", modified("config.yml", "a: 2", "a: 3"))
	assert.True(t, *res.NoThread)
	e.exec(`INSERT INTO swap_ops (id, kind, stage, from_orb_id, to_orb_id, target_provider, target_type, requested_by, created_at, updated_at)
		VALUES ('op', 'snapshot', 'target', 'orb-1', 'orb-2', 'local', 'small', 'owner', 1, 1)`)
	e.exec(`INSERT INTO swap_op_threads (op_id, thread_id) VALUES ('op', ?)`, thrA)
	e.keep("orb-2", modified("config.yml", "a: 2", "a: 3"))
	got := e.list(thrA).Copies
	require.Len(t, got, 1)
	assert.Equal(t, apigen.ConfigCopyArchived, got[0].Outcome, "可能搬不成，不能说现在就换了")
	assert.Empty(t, e.list(thrB).Copies)
}

// 库里、磁盘上没有任何明文；展示与缺省下载都遮住登记过的与写在密钥键上的；原文只在明确要求时给出，而且一字不差。
func TestSecretsNeverInPlaintext(t *testing.T) {
	e := newEnv(t)
	prose := "照抄这句：correct horse battery"
	content := "providers:\n  a:\n    apiKey: " + known + "\n  b:\n    apiKey: \"" + handwritten1 + "\"\n    maxTokens: 8192\n    apiKeyEnv: B_API_KEY\nnote: " + prose + "\n"
	used := "providers:\n  a:\n    apiKey: oryn-ph-sec_1\n  c:\n    token: " + known + "\n"
	e.keep("orb-1", modified("models.yml", content, used), apigen.LinkCtlConfigKeepFile{Path: "skills/x.bin", Kind: apigen.ConfigCopyCreated, ContentB64: new(b64("\x00" + known))})
	_, err := e.st.DB.Exec(`PRAGMA wal_checkpoint(TRUNCATE)`)
	require.NoError(t, err)
	err = filepath.WalkDir(e.dir, func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, err := os.ReadFile(p)
		for _, s := range []string{known, handwritten1, prose} {
			assert.NotContains(t, string(b), s, p)
			assert.NotContains(t, string(b), b64(s), p)
		}
		return err
	})
	require.NoError(t, err)

	ids := map[string]string{}
	for _, c := range e.list(thrA).Copies {
		ids[c.Path] = c.ID
	}
	c, err := e.Content(t.Context(), thrA, ids["models.yml"])
	require.NoError(t, err)
	assert.Equal(t, strings.NewReplacer(known, "[REDACTED:model/a]", handwritten1, handwritten).Replace(content), *c.Text)
	assert.Contains(t, *c.Patch, "-    token: [REDACTED:model/a]\n")
	assert.NotContains(t, *c.Patch, known)
	assert.NotContains(t, *c.Patch, handwritten1)
	assert.Equal(t, 3, c.Masked)

	_, masked, err := e.File(t.Context(), thrA, ids["models.yml"], false)
	require.NoError(t, err)
	assert.Equal(t, *c.Text, string(masked))
	name, orig, err := e.File(t.Context(), thrA, ids["models.yml"], true)
	require.NoError(t, err)
	assert.Equal(t, "models.yml", name)
	assert.Equal(t, content, string(orig))

	// 打不了码的只给文件名；读不到密钥时不给内容
	c, err = e.Content(t.Context(), thrA, ids["skills/x.bin"])
	require.NoError(t, err)
	assert.Nil(t, c.Text)
	assert.Equal(t, hiddenBinary, *c.Unavailable)
	_, _, err = e.File(t.Context(), thrA, ids["skills/x.bin"], false)
	var he *HiddenError
	require.ErrorAs(t, err, &he)
	e.secrets.err = context.DeadlineExceeded
	_, err = e.Content(t.Context(), thrA, ids["models.yml"])
	require.ErrorIs(t, err, ErrSecretsUnavailable)
	e.secrets.err = secrets.ErrUnreadable
	_, err = e.Content(t.Context(), thrA, ids["models.yml"])
	require.ErrorIs(t, err, secrets.ErrUnreadable)

	// 别的线程拿到 id 也看不到
	e.exec(`DELETE FROM config_copy_threads WHERE thread_id = ?`, thrB)
	_, err = e.Content(t.Context(), thrB, ids["models.yml"])
	require.ErrorIs(t, err, ErrNotFound)
	require.ErrorIs(t, e.Delete(t.Context(), thrB, ids["models.yml"]), ErrNotFound)
}

// 换掉、删掉的旧密钥在内容、差异与下载里照样遮住，不管旧值有没有来得及换成指纹。
func TestRetiredSecretsStayMasked(t *testing.T) {
	const second = "second-registered-9876543210zyxw"
	e := newEnv(t)
	put := func(v string) {
		t.Helper()
		_, err := e.vault.Put(t.Context(), "model/a", "proxy", v, nil)
		require.NoError(t, err)
	}
	put(second) // known 换掉了
	require.NoError(t, e.secrets.Drain(t.Context()))
	put("third-registered-55555555555555")
	e.exec(`DELETE FROM secrets WHERE name = 'model/a'`) // 后两个还没换成指纹
	e.keep("orb-1", modified("AGENTS.md", "用 "+known+" 登录\n也可以用 "+second+"\n", "旧的 "+known+"\n"))
	id := e.list(thrA).Copies[0].ID
	check := func() {
		t.Helper()
		c, err := e.Content(t.Context(), thrA, id)
		require.NoError(t, err)
		assert.Equal(t, "用 [REDACTED:retired] 登录\n也可以用 [REDACTED:retired]\n", *c.Text)
		_, file, err := e.File(t.Context(), thrA, id, false)
		require.NoError(t, err)
		for _, s := range []string{*c.Text, *c.Patch, string(file)} {
			assert.NotContains(t, s, known)
			assert.NotContains(t, s, second)
		}
	}
	check()
	require.NoError(t, e.secrets.Drain(t.Context()))
	check()
}

// 数据盘写满、写库失败、加密失败、读回来对不上：都不报成已留好，并列在「没能留底」里；恢复后同样的内容只存一份。
func TestKeepFailures(t *testing.T) {
	big := strings.Repeat("0123456789abcdef", 1<<13)
	for name, tc := range map[string]struct {
		reason string
		fault  func(t *testing.T, e *env) (restore func())
	}{
		"盘满": {reasonDiskFull, func(t *testing.T, e *env) func() {
			var pages int
			require.NoError(t, e.st.DB.QueryRow(`PRAGMA page_count`).Scan(&pages))
			_, err := e.st.DB.Exec(`PRAGMA max_page_count = ` + itoa(pages+2))
			require.NoError(t, err)
			return func() { _, _ = e.st.DB.Exec(`PRAGMA max_page_count = 1073741823`) }
		}},
		"写库失败": {reasonFailed, func(t *testing.T, e *env) func() { return storetest.Break(t, e.st, "config_copies") }},
		"加密失败": {reasonFailed, func(_ *testing.T, e *env) func() {
			good := e.cfg.Box
			e.cfg.Box = brokenBox{good}
			return func() { e.cfg.Box = good }
		}},
		"读回来对不上": {reasonFailed, func(t *testing.T, e *env) func() {
			e.exec(`CREATE TRIGGER corrupt AFTER INSERT ON config_copies BEGIN UPDATE config_copies SET content_enc = x'00' WHERE id = NEW.id; END`)
			return func() { e.exec(`DROP TRIGGER corrupt`); e.exec(`DELETE FROM config_copies`) }
		}},
	} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t)
			restore := tc.fault(t, e)
			res := e.keep("orb-1", modified("config.yml", big, "a: 3"), modified("models.yml", "m", "n"))
			restore()
			assert.Nil(t, res.Files[0].Sha256)
			assert.Equal(t, tc.reason, *res.Files[0].Error)
			l := e.list(thrA)
			assert.Equal(t, []apigen.ConfigUnsaved{
				{Path: "config.yml", Reason: tc.reason, InUse: true}, {Path: "models.yml", Reason: tc.reason, InUse: false},
			}, l.Unsaved)
			assert.Equal(t, 1, e.changed)

			res = e.keep("orb-1", modified("config.yml", big, "a: 3"), modified("models.yml", "m", "n"))
			assert.NotNil(t, res.Files[0].Sha256)
			l = e.list(thrA)
			assert.Empty(t, l.Unsaved)
			assert.Len(t, l.Copies, 2)
		})
	}
}

// 主密钥丢了或换过：旧的留底明说解不开，仍能删；同样的内容能重新留底。
func TestMasterKeyReplaced(t *testing.T) {
	e := newEnv(t)
	e.keep("orb-1", modified("config.yml", "a: 2", "a: 1"))
	old := e.list(thrA).Copies[0].ID
	box, err := secrets.New(bytes.Repeat([]byte{9}, 32))
	require.NoError(t, err)
	e.cfg.Box = box
	_, err = e.Content(t.Context(), thrA, old)
	require.ErrorIs(t, err, ErrCopyUnreadable)
	_, _, err = e.File(t.Context(), thrA, old, true)
	require.ErrorIs(t, err, ErrCopyUnreadable)

	res := e.keep("orb-1", modified("config.yml", "a: 2", "a: 1"))
	assert.NotNil(t, res.Files[0].Sha256)
	l := e.list(thrA)
	require.Len(t, l.Copies, 2)
	require.NoError(t, e.Delete(t.Context(), thrA, old))
	_, orig, err := e.File(t.Context(), thrA, e.list(thrA).Copies[0].ID, true)
	require.NoError(t, err)
	assert.Equal(t, "a: 2", string(orig))
}

// brokenBox 只能解密，不能加密。
type brokenBox struct{ Sealer }

func (brokenBox) Seal(string, []byte) ([]byte, error) { return nil, errors.New("seal failed") }

func itoa(n int) string { b, _ := json.Marshal(n); return string(b) }

func TestMask(t *testing.T) {
	m, err := newEnv(t).masker(t.Context())
	require.NoError(t, err)
	for in, want := range map[string]string{
		`{"headers":{"Authorization":"Bearer abc def"},"x":1}`: `{"headers":{"Authorization":"[REDACTED]"},"x":1}`,
		"password = hunter2":                    "password = [REDACTED]",
		"- api_key: 'k v'":                      "- api_key: '[REDACTED]'",
		"apiKey: ${oryn:secret:model/a/key}":    "apiKey: ${oryn:secret:model/a/key}",
		"apiKey: OPENAI_API_KEY":                "apiKey: OPENAI_API_KEY",
		"maxTokens: 4096\nthresholdTokens: 1":   "maxTokens: 4096\nthresholdTokens: 1",
		"见 https://u:sekret1@h.example/x":       "见 https://u:[REDACTED:credential]@h.example/x",
		"用 aB3dE6gH9jK2mN5pQ8sT1vW4yZ7bC0dF 登录": "用 [REDACTED] 登录",
	} {
		got, _ := m.mask(in)
		assert.Equal(t, want, got)
	}
}
