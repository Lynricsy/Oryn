package threads

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/store/db"
)

func (l lineageScene) copyOf(id, orig string) {
	l.t.Helper()
	require.NoError(l.t, l.st.Tx(l.ctx, func(q *db.Queries) error {
		if isLibraryRef(id) {
			if err := q.InsertAssistantFile(l.ctx, db.InsertAssistantFileParams{ID: id, Name: "f.png", Mime: "image/png", Size: 1, Sha256: id, Scope: "shared", Source: "upload", CreatedAt: 1}); err != nil {
				return err
			}
		} else if err := q.InsertAttachment(l.ctx, db.InsertAttachmentParams{ID: id, ThreadID: &l.scope, Name: "f.png", Mime: "image/png", Size: 1, Sha256: id, CreatedAt: 1}); err != nil {
			return err
		}
		return RecordCopy(l.ctx, q, l.scope, id, orig, 1)
	}))
}

func (f *fixture) exec(q string, args ...any) {
	f.t.Helper()
	_, err := f.st.DB.ExecContext(f.ctx, q, args...)
	require.NoError(f.t, err)
}

func (f *fixture) count(q string) (n int) {
	f.t.Helper()
	require.NoError(f.t, f.st.DB.QueryRowContext(f.ctx, q).Scan(&n))
	return n
}

func libID(name string) string { return "afl_" + strings.TrimPrefix(attID(name), "att_") }

// 原图经几个对话与共享文件辗转复制到另一个对话，中间那几段的对话与文件都删掉、清理也跑过之后，给原图打码仍拦得住那一头的；
// 删掉的先后不影响结果。两头都没了之后，记录一行不剩。
func TestRedactionReachesAcrossDeletedCopies(t *testing.T) {
	for _, hops := range []int{1, 2, 3} {
		for _, order := range []string{"先删对话", "先删文件", "交错"} {
			t.Run(fmt.Sprintf("隔 %d 段/%s", hops, order), func(t *testing.T) {
				f := newFixture(t, Config{})
				src, last := f.scene(), f.scene()
				src.upload("a", "a.png")
				last.upload("other", "a.png") // 同名、不同源
				var threads, files []string
				prev := attID("a")
				for i := range hops {
					mid := f.scene()
					att, lib := attID(fmt.Sprintf("w%d", i)), libID(fmt.Sprintf("s%d", i))
					if i == 0 {
						src.copyOf(att, prev) // 派线程时登记在发起的对话里
						f.exec(`UPDATE attachments SET thread_id = ? WHERE id = ?`, mid.scope, att)
					} else {
						mid.copyOf(att, prev)
					}
					mid.copyOf(lib, att)
					threads, files, prev = append(threads, mid.scope), append(files, lib), lib
				}
				last.copyOf(attID("v"), prev)

				gc := func() { require.NoError(t, DropOrphanMarks(f.ctx, f.st, time.Now().UnixMilli())) }
				dropThread := func(id string) { f.exec(`DELETE FROM threads WHERE id = ?`, id); gc() }
				dropFile := func(id string) { f.exec(`DELETE FROM assistant_files WHERE id = ?`, id); gc() }
				switch order {
				case "先删对话":
					for _, id := range threads {
						dropThread(id)
					}
					for _, id := range files {
						dropFile(id)
					}
				case "先删文件":
					for _, id := range files {
						dropFile(id)
					}
					for _, id := range slices.Backward(threads) {
						dropThread(id)
					}
				default:
					for i := range hops {
						dropFile(files[i])
						dropThread(threads[i])
					}
				}
				withheldAmong := func() []string {
					list, err := f.st.Q.ListWithheldAmong(f.ctx, []string{attID("a"), attID("v"), attID("other")})
					require.NoError(t, err)
					return list
				}
				src.mark("a", "m1")
				assert.Equal(t, []string{attID("a"), attID("v")}, withheldAmong())

				dropThread(src.scope)
				assert.Equal(t, []string{attID("a"), attID("v")}, withheldAmong(), "原对话也删了，那一头照旧不可发送")
				dropThread(last.scope)
				assert.Zero(t, f.count(`SELECT COUNT(*) FROM attachment_lineage`), "用不上的来源关系都清掉了")
				assert.Zero(t, f.count(`SELECT COUNT(*) FROM withheld_attachments`))
			})
		}
	}
}

// 首页的来源关系近期的留下，过期又没有文件的清掉；仍连着现存文件的不论多旧都留下。
func TestDropOrphanMarksHome(t *testing.T) {
	f := newFixture(t, Config{})
	home := lineageScene{f, HomeComposerID}
	home.copyOf(libID("kept"), libID("gone"))
	f.exec(`INSERT INTO attachment_lineage (scope, thread_id, child, parent, kind, name, created_at) VALUES ('home', NULL, 'k-old', 'att_old', 'same', '', 1), ('home', NULL, 'k-new', 'att_new', 'same', '', 100)`)
	require.NoError(t, DropOrphanMarks(f.ctx, f.st, 50))
	assert.Zero(t, f.count(`SELECT COUNT(*) FROM attachment_lineage WHERE child = 'k-old'`))
	assert.Equal(t, 2, f.count(`SELECT COUNT(*) FROM attachment_lineage`))
}
