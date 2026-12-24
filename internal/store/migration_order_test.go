package store

import (
	"io/fs"
	"os"
	"strings"
	"testing"

	"github.com/pressly/goose/v3"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// skippedMigrations 是从没有用过、也不能再用的编号，不再增加。
var skippedMigrations = []int64{68, 84, 85, 153, 163, 164, 169, 172, 173}

// 新迁移只能接在最后一个之后。数据库用到了 N 之后，再出现编号小于 N 的迁移，goose 拒绝执行，orynd 起不来；
// 全新建库按编号从头执行，看不出这个问题。
//
// 每个新迁移还要把自己的文件名写进 latest_migration.txt：两个 PR 各加一个迁移时，后合并的那个在这里产生 Git 冲突，
// 不会拿着合并前的 CI 结果合进去。
func TestMigrationOrder(t *testing.T) {
	files, err := fs.Glob(migrationsFS, "migrations/*.sql") // 按文件名排序；编号固定四位，即按编号排序
	require.NoError(t, err)
	require.NotEmpty(t, files)
	var missing []int64
	next := int64(1)
	for _, f := range files {
		v, err := goose.NumericComponent(f)
		require.NoError(t, err)
		require.GreaterOrEqual(t, v, next, "%s：编号重复或不是四位", f)
		for ; next < v; next++ {
			missing = append(missing, next)
		}
		next = v + 1
	}
	assert.Equal(t, skippedMigrations, missing, "新迁移的编号必须是现有最大编号加一：不能补用跳过的编号，也不能再跳号")

	latest, err := os.ReadFile("latest_migration.txt")
	require.NoError(t, err)
	assert.Equal(t, strings.TrimPrefix(files[len(files)-1], "migrations/"), strings.TrimSpace(string(latest)),
		"把最后一个迁移的文件名写进 internal/store/latest_migration.txt")
}
