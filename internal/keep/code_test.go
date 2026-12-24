package keep

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/sha1" //nolint:gosec // git 的 pack 校验和
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/orbs"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

// fakeCode 按 orbd 的约定应答 /keep/repos*。
type fakeCode struct {
	repos []apigen.OrbKeepRepo
	packs []apigen.OrbKeepPackRequest // 收到的打包请求
	// onPack 在打包途中运行；half 让 pack 只传一半；big 让 pack 落到文件里。
	onPack    func()
	half, big bool

	restored map[string][]string // 放回请求：路径 -> 收到的条目
	answer   map[string]apigen.KeptRestoreResult
}

func jsonResp(v any) (*http.Response, error) {
	b, err := json.Marshal(v)
	return &http.Response{StatusCode: 200, Body: io.NopCloser(bytes.NewReader(b))}, err
}

func (f *fakeOrb) KeepRepos(_ context.Context, _, _, path string, body io.Reader) (*http.Response, error) {
	c := &f.code
	switch path {
	case "/keep/repos":
		return jsonResp(apigen.OrbKeepRepoList{Repos: c.repos})
	case "/keep/repos/pack":
		var req apigen.OrbKeepPackRequest
		if err := json.NewDecoder(body).Decode(&req); err != nil {
			return nil, err
		}
		c.packs = append(c.packs, req)
		if c.onPack != nil {
			c.onPack()
		}
		data := []byte("PACK----head" + strings.Join(req.Want, ","))
		if c.big {
			data = append(data, bytes.Repeat([]byte("x"), 200<<10)...)
		}
		sum := sha1.Sum(data) //nolint:gosec
		data = append(data, sum[:]...)
		if c.half {
			data = data[:len(data)/2]
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(bytes.NewReader(data))}, nil
	case "/keep/repos/restore":
		tr := tar.NewReader(body)
		var meta apigen.OrbKeepRestoreMeta
		var entries []string
		for {
			h, err := tr.Next()
			if errors.Is(err, io.EOF) {
				break
			}
			if err != nil {
				return nil, err
			}
			if h.Name == "meta.json" {
				if err := json.NewDecoder(tr).Decode(&meta); err != nil {
					return nil, err
				}
				continue
			}
			b, err := io.ReadAll(tr)
			if err != nil {
				return nil, err
			}
			entries = append(entries, h.Name+"="+string(b[len("PACK----head"):len(b)-sha1.Size]))
		}
		if c.restored == nil {
			c.restored = map[string][]string{}
		}
		c.restored[meta.Repo.Path] = entries
		res, ok := c.answer[meta.Repo.Path]
		if !ok {
			return nil, &orbs.OrbdError{Status: 500, Code: "internal", Message: "disk full"}
		}
		return jsonResp(res)
	}
	return nil, errors.New("unexpected " + path)
}

func repo(path, tag, snapshot string) apigen.OrbKeepRepo {
	return apigen.OrbKeepRepo{Path: path, Tag: tag, Snapshot: &snapshot, Commits: []apigen.KeptCommit{}, Changes: []apigen.KeptChange{},
		Skipped: []apigen.KeptSkip{}, Refs: []apigen.KeptRef{}, Bases: []string{}, Lfs: []apigen.KeptLfs{}}
}

func (e *env) syncRepos(rs ...apigen.OrbKeepRepo) error {
	e.orb.code.repos = rs
	return e.syncCode(e.t.Context(), "orb-1")
}

// 每轮只取增量，没变化的一轮不取也不写；全部推送之后删掉。
func TestCodeIncremental(t *testing.T) {
	e := newEnv(t)
	require.NoError(t, e.syncRepos(repo("work", "1", "aaa")))
	require.NoError(t, e.syncRepos(repo("work", "1", "aaa")))
	require.Len(t, e.orb.code.packs, 1, "没变化的一轮不打包")
	assert.Empty(t, e.orb.code.packs[0].Have)

	require.NoError(t, e.syncRepos(repo("work", "2", "bbb")))
	require.Len(t, e.orb.code.packs, 2)
	assert.Equal(t, []string{"aaa"}, e.orb.code.packs[1].Have, "只取上一份之后的")
	assert.Equal(t, 2, e.count(`SELECT COUNT(*) FROM kept_blobs`))

	clean := repo("work", "", "")
	clean.Clean, clean.Snapshot = true, nil
	require.NoError(t, e.syncRepos(clean))
	assert.Zero(t, e.count(`SELECT (SELECT COUNT(*) FROM kept_repos) + (SELECT COUNT(*) FROM kept_blobs)`))
}

// 传到一半断开：上一份原样留着，下次从上一份接着取。
func TestCodeHalfPackKeepsPrevious(t *testing.T) {
	e := newEnv(t)
	e.orb.code.big = true
	require.NoError(t, e.syncRepos(repo("work", "1", "aaa")))
	e.orb.code.half = true
	require.Error(t, e.syncRepos(repo("work", "2", "bbb")))
	assert.Equal(t, 1, e.count(`SELECT COUNT(*) FROM kept_repos WHERE tag = '1'`))
	assert.Len(t, e.onDisk(), 1, "半份的文件已删掉")
	e.orb.code.half = false
	require.NoError(t, e.syncRepos(repo("work", "2", "bbb")))
	assert.Equal(t, []string{"aaa"}, e.orb.code.packs[2].Have)
}

// 取增量的途中主人删掉了这一份：增量没有底本，要重新取完整的一份。
func TestCodeDeletedWhileSaving(t *testing.T) {
	e := newEnv(t)
	require.NoError(t, e.syncRepos(repo("work", "1", "aaa")))
	e.orb.code.onPack = func() {
		e.orb.code.onPack = nil
		e.exec(`DELETE FROM kept_repos`)
	}
	require.NoError(t, e.syncRepos(repo("work", "2", "bbb")))
	require.Len(t, e.orb.code.packs, 3)
	assert.Empty(t, e.orb.code.packs[2].Have, "重新取的是完整的一份")
	assert.Equal(t, 1, e.count(`SELECT COUNT(*) FROM kept_repo_packs`))
}

// 关闭之后不再写，正在取的那一份也不登记；已有的留到主人删除。
func TestCodeTurnedOff(t *testing.T) {
	e := newEnv(t)
	e.exec(`INSERT INTO projects (id, name, created_at, updated_at) VALUES ('prj-1', 'p', 1, 1)`)
	e.exec(`UPDATE threads SET project_id = 'prj-1' WHERE id = '` + thrA + `'`)
	e.exec(`UPDATE orbs SET project_id = 'prj-1'`)
	e.orb.code.big = true
	require.NoError(t, e.syncRepos(repo("work", "1", "aaa")))
	e.orb.code.onPack = func() { e.exec(`UPDATE projects SET keep_unpushed = 0`) }
	require.NoError(t, e.syncRepos(repo("work", "2", "bbb")))
	require.NoError(t, e.syncRepos(repo("work", "3", "ccc")))
	assert.Len(t, e.orb.code.packs, 2, "关闭之后不再向 orb 取")
	assert.Equal(t, 1, e.count(`SELECT COUNT(*) FROM kept_repos WHERE tag = '1'`))
	assert.Len(t, e.onDisk(), 1)

	n, bytes, err := e.ProjectCode(t.Context(), "prj-1")
	require.NoError(t, err)
	assert.Equal(t, 1, n)
	assert.Greater(t, bytes, int64(200<<10))
	require.NoError(t, e.DeleteProjectCode(t.Context(), "prj-1"))
	assert.Zero(t, e.count(`SELECT (SELECT COUNT(*) FROM kept_repos) + (SELECT COUNT(*) FROM kept_blobs)`))
}

// 换到新环境：没冲突的放回，有冲突的等主人选，失败的如实写；三种都不丢留存，放回过的不重复放。
func TestCodeCarry(t *testing.T) {
	e := newEnv(t)
	ctx := t.Context()
	files := repo("plain", "x", "")
	files.Snapshot, files.Problem = nil, new(apigen.OrbKeepRepoProblemNotGit)
	e.exec(`INSERT INTO entries (thread_id, seq, file, entry_id, type, ts, payload) VALUES ('` + thrA + `', 7, 'a.jsonl', 'e1', 'message', 5,
		'{"message":{"role":"user","content":"改一下登录页"}}')`)
	require.NoError(t, e.syncRepos(repo("a", "1", "aaa"), repo("b", "1", "bbb"), repo("c", "1", "ccc"), files))
	require.NoError(t, e.syncRepos(repo("a", "2", "aa2"), repo("b", "1", "bbb"), repo("c", "1", "ccc"), files))

	require.NoError(t, e.st.Q.CreateOrb(ctx, db.CreateOrbParams{ID: "orb-2", TokenHash: "h2", Type: "small", State: "ready", CreatedAt: 2, ProviderID: "local"}))
	e.orb.code.answer = map[string]apigen.KeptRestoreResult{
		"a": {State: apigen.KeptRestoreResultStateRestored, Changes: []apigen.KeptChange{{Path: "login.ts", Status: apigen.KeptChangeStatusModified}}, ChangeCount: new(1)},
		"b": {State: apigen.KeptRestoreResultStateChoose, Reason: new(apigen.RemoteAhead)},
	}
	note, err := e.CarryCode(ctx, "orb-1", "orb-2")
	require.NoError(t, err)
	assert.Equal(t, []string{"pack/0=aaa", "pack/1=aa2"}, e.orb.code.restored["a"], "完整的一份与增量按顺序给出")
	lines := strings.Split(note, "\n")
	require.Len(t, lines, 5, note)
	assert.Contains(t, lines[1], "login.ts")
	assert.Contains(t, lines[1], "改一下登录页", "写明来自哪一轮")
	assert.Contains(t, lines[2], "NOT")
	assert.Contains(t, lines[3], "could NOT be put back")
	assert.Contains(t, lines[4], "not a git repository")

	e.exec(`INSERT INTO swap_ops (id, kind, stage, from_orb_id, to_orb_id, target_provider, target_type, requested_by, created_at, updated_at, finished_at)
		VALUES ('swp-1', 'renew', 'done', 'orb-1', 'orb-2', 'local', 'small', 'owner', 1, 1, 1)`)
	e.exec(`INSERT INTO swap_op_threads (op_id, thread_id) VALUES ('swp-1', '` + thrA + `')`)
	e.exec(`UPDATE threads SET orb_id = 'orb-2' WHERE id = '` + thrA + `'`)
	th, err := e.st.Q.GetThread(ctx, thrA)
	require.NoError(t, err)
	code, err := e.Code(ctx, th)
	require.NoError(t, err)
	got, byPath := map[string]string{}, map[string]string{}
	for _, r := range code.Repos {
		assert.False(t, r.Current)
		byPath[r.Repo.Path] = r.ID
		if r.Result != nil {
			got[r.Repo.Path] = string(r.Result.State)
			assert.Equal(t, int64(7), r.Turn.Seq)
		}
	}
	assert.Equal(t, map[string]string{"a": "restored", "b": "choose", "c": "failed"}, got)

	e.orb.code.restored = nil
	res, note, err := e.RestoreCode(ctx, th, byPath["a"], apigen.KeptRestoreModeAuto)
	require.NoError(t, err)
	assert.Equal(t, apigen.KeptRestoreResultStateRestored, res.State)
	assert.Empty(t, note, "已经放回过：不再告诉 agent 一遍")
	assert.Empty(t, e.orb.code.restored, "也不再发给 orb")

	e.orb.code.answer["c"] = apigen.KeptRestoreResult{State: apigen.KeptRestoreResultStateRestored}
	_, note, err = e.RestoreCode(ctx, th, byPath["c"], apigen.KeptRestoreModeInPlace)
	require.NoError(t, err)
	assert.Contains(t, note, "~/c")
	_, _, err = e.RestoreCode(ctx, th, byPath["plain"], apigen.KeptRestoreModeAuto)
	require.ErrorIs(t, err, ErrNotRestorable)
}

// 只恢复了数据库：内容文件不在，放回时如实报缺失，不发半份给 orb；原环境还在的下一轮重新存完整的一份。
func TestCodeContentMissing(t *testing.T) {
	e := newEnv(t)
	e.orb.code.big = true
	require.NoError(t, e.syncRepos(repo("work", "1", "aaa")))
	files := e.onDisk()
	require.Len(t, files, 1)
	require.NoError(t, os.Remove(filepath.Join(e.dir, DirName, files[0])))

	th, err := e.st.Q.GetThread(t.Context(), thrA)
	require.NoError(t, err)
	code, err := e.Code(t.Context(), th)
	require.NoError(t, err)
	require.NotNil(t, code.Repos[0].Missing)

	e.exec(`UPDATE threads SET orb_id = NULL`)
	note, err := e.CarryCode(t.Context(), "orb-1", "orb-2")
	require.NoError(t, err)
	assert.Contains(t, note, "could NOT be put back")
	assert.Empty(t, e.orb.code.restored)

	require.NoError(t, e.syncRepos(repo("work", "1", "aaa")))
	require.Len(t, e.orb.code.packs, 2, "内容没变也要重新存")
	assert.Empty(t, e.orb.code.packs[1].Have)
	assert.Len(t, e.onDisk(), 1)
}
