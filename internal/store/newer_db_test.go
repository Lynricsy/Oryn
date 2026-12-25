package store

import (
	"testing"

	"github.com/stretchr/testify/require"
)

// 退回旧版程序时，库已由新版升级过：拒绝打开并说明怎么办，库原样不动。
func TestOpenRefusesNewerDatabase(t *testing.T) {
	dir := t.TempDir()
	st, err := Open(t.Context(), dir)
	require.NoError(t, err)
	_, err = st.DB.Exec(`INSERT INTO goose_db_version (version_id, is_applied) VALUES (999999, 1)`)
	require.NoError(t, err)
	require.NoError(t, st.Close())

	_, err = Open(t.Context(), dir)
	require.ErrorContains(t, err, "999999")
	require.ErrorContains(t, err, "备份")
}
