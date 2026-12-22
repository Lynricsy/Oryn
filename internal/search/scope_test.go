package search

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/store/db"
)

// scoped 建两条范围内（Space s1）与一条范围外的线程。
func scoped(t *testing.T) *fixture {
	f := newFixture(t)
	for i, id := range []string{"in1", "in2", "out"} {
		f.thread(id, int64(i+1))
	}
	_, err := f.st.DB.ExecContext(f.ctx, `UPDATE threads SET space_id = CASE id WHEN 'out' THEN 's2' ELSE 's1' END`)
	require.NoError(t, err)
	require.NoError(t, Backfill(f.ctx, f.st))
	return f
}

// params 是不脱敏、全部打得开的参数。
func (f *fixture) params(q string) ScopeParams {
	return ScopeParams{Q: q, Scope: Scope{SpaceID: "s1"}, Limit: 5,
		Mask: func(context.Context) (func(string) string, error) { return func(s string) string { return s }, nil },
		Readable: func(ctx context.Context, id string) (map[int64]struct{}, error) {
			rows, err := f.st.DB.QueryContext(ctx, `SELECT seq FROM entries WHERE thread_id = ?`, id)
			if err != nil {
				return nil, err
			}
			defer rows.Close()
			out := map[int64]struct{}{}
			for rows.Next() {
				var n int64
				if err := rows.Scan(&n); err != nil {
					return nil, err
				}
				out[n] = struct{}{}
			}
			return out, rows.Err()
		}}
}

// 范围外的消息再多，也不占候选与短词扫描的预算，不影响结果和「没查完」。
func TestScopeBudgetIgnoresOutside(t *testing.T) {
	f := scoped(t)
	f.svc.candidates, f.svc.shortScan = 3, 3
	f.msg("in1", "s.jsonl", "a", "user", 1, "needle zq inside")
	for i := range 20 {
		f.msg("out", "s.jsonl", fmt.Sprintf("o%d", i), "user", int64(100+i), "needle zq outside")
	}
	for _, q := range []string{"needle", "zq"} {
		res, err := f.svc.SearchScope(f.ctx, f.params(q))
		require.NoError(t, err)
		require.Len(t, res.Hits, 1, q)
		assert.Equal(t, "in1", res.Hits[0].ThreadID)
		assert.False(t, res.Incomplete, q)
		assert.False(t, res.More, q)
	}
}

// 预算用完（候选太多，或短词没扫完）与超时都给同一个「没查完」，不当成没有结果，也不区分原因。
func TestScopeIncomplete(t *testing.T) {
	f := scoped(t)
	for i := range 6 {
		f.msg("in1", "s.jsonl", fmt.Sprintf("m%d", i), "user", int64(10+i), "needle hidden")
	}
	f.msg("in2", "s.jsonl", "old", "user", 1, "zq")
	hideAll := f.params("needle")
	hideAll.Mask = func(context.Context) (func(string) string, error) {
		return func(s string) string { return strings.ReplaceAll(s, "needle", "[REDACTED:needle]") }, nil
	}
	res, err := f.svc.SearchScope(f.ctx, hideAll)
	require.NoError(t, err)
	assert.Equal(t, ScopeResults{}, res, "全被遮住：与没有命中一样")

	want := ScopeResults{Incomplete: true}
	f.svc.candidates = 3
	res, err = f.svc.SearchScope(f.ctx, hideAll)
	require.NoError(t, err)
	assert.Equal(t, want, res, "候选预算")
	f.svc.candidates, f.svc.shortScan = scopeCandidates, 3
	res, err = f.svc.SearchScope(f.ctx, f.params("zq"))
	require.NoError(t, err)
	assert.Equal(t, want, res, "短词扫描预算")
	f.svc.shortScan, f.svc.timeout = shortScanBudget, time.Nanosecond
	res, err = f.svc.SearchScope(f.ctx, f.params("needle"))
	require.NoError(t, err)
	assert.Equal(t, want, res, "超时")
	// 超时也照样要取到脱敏用的密钥
	bad := f.params("needle")
	bad.Mask = func(context.Context) (func(string) string, error) { return nil, errors.New("unreadable") }
	_, err = f.svc.SearchScope(f.ctx, bad)
	assert.EqualError(t, err, "unreadable")
	ctx, cancel := context.WithCancel(f.ctx)
	cancel()
	_, err = f.svc.SearchScope(ctx, f.params("needle"))
	assert.ErrorIs(t, err, context.Canceled, "调用方取消不算没查完")
}

// runner、隐藏线程与协调对话虽在本 Space 名下，也在查询里就排除：不返回，也不占预算。
func TestScopeExcludesOtherKinds(t *testing.T) {
	for id, set := range map[string]string{
		"cwd": `cwd = '/x'`, "runner": `orb_id = 'orb-r'`, "hidden": `hidden = 1`, "space": `kind = 'space'`, "assistant": `kind = 'assistant'`,
	} {
		t.Run(id, func(t *testing.T) {
			f := scoped(t)
			f.svc.candidates, f.svc.shortScan = 1, 1
			f.msg("in1", "s.jsonl", "a", "user", 1, "needle zq")
			f.thread(id, 9)
			f.msg(id, "s.jsonl", "m-"+id, "user", 100, "needle zq")
			if id == "runner" {
				require.NoError(t, f.st.Q.CreateProvider(f.ctx, db.CreateProviderParams{ID: "prov_1", Name: "p", TokenHash: "h", CreatedAt: 1}))
				err := f.st.Q.CreateOrb(f.ctx, db.CreateOrbParams{ID: "orb-r", ProviderID: "prov_1", Type: "t", State: "ready", StateChangedAt: 1, TokenHash: "o", CreatedAt: 1, Kind: new("runner")})
				require.NoError(t, err)
			}
			_, err := f.st.DB.ExecContext(f.ctx, `UPDATE threads SET space_id = 's1', `+set+` WHERE id = ?`, id)
			require.NoError(t, err)
			for _, q := range []string{"needle", "zq"} {
				res, err := f.svc.SearchScope(f.ctx, f.params(q))
				require.NoError(t, err)
				require.Len(t, res.Hits, 1, q)
				assert.Equal(t, "in1", res.Hits[0].ThreadID)
				assert.False(t, res.Incomplete, q)
			}
		})
	}
}

// 索引行 id 会被复用：取候选之后原消息被删、同一个 id 落到范围外的消息上时，不能把它的正文算在原线程名下；线程在这期间离开范围
// 也不再取它的正文。
func TestScopeBodyBoundToCandidate(t *testing.T) {
	for name, change := range map[string]func(*testing.T, *fixture){
		"行 id 被范围外的消息复用": func(t *testing.T, f *fixture) {
			id := func(thread string) (n int64) {
				require.NoError(t, f.st.DB.QueryRowContext(f.ctx, `SELECT id FROM search_docs WHERE thread_id = ?`, thread).Scan(&n))
				return n
			}
			was := id("in1")
			_, err := f.st.DB.ExecContext(f.ctx, `DELETE FROM entries WHERE thread_id = 'in1'`)
			require.NoError(t, err)
			f.msg("out", "s.jsonl", "o", "user", 2, "needle OUTSIDE")
			require.Equal(t, was, id("out"), "前提：行 id 被复用")
		},
		"行 id 被同线程的另一条消息复用": func(t *testing.T, f *fixture) {
			_, err := f.st.DB.ExecContext(f.ctx, `DELETE FROM entries WHERE thread_id = 'in1'`)
			require.NoError(t, err)
			f.msg("in1", "s.jsonl", "b", "user", 2, "needle OUTSIDE")
		},
		"线程离开范围": func(t *testing.T, f *fixture) {
			_, err := f.st.DB.ExecContext(f.ctx, `UPDATE threads SET space_id = 's2' WHERE id = 'in1'`)
			require.NoError(t, err)
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := scoped(t)
			f.msg("in1", "s.jsonl", "a", "user", 1, "needle inside")
			p := f.params("needle")
			// 活动分支按候选当时的样子：这里只看取正文这一步
			p.Readable = func(context.Context, string) (map[int64]struct{}, error) {
				return map[int64]struct{}{1: {}, 2: {}, 3: {}}, nil
			}
			p.Mask = func(context.Context) (func(string) string, error) {
				change(t, f)
				return func(s string) string { return s }, nil
			}
			res, err := f.svc.SearchScope(f.ctx, p)
			require.NoError(t, err)
			assert.Empty(t, res.Hits)
		})
	}
}
