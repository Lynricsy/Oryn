package orbdrt

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Lynricsy/Oryn/internal/apigen"
)

// 留足 JSON 转义（每字节最多 6 字节）与结构开销，不触及代理的 32 MiB 上限。
const sqliteBudget = 4 << 20

func (r *Runtime) handleSQLite(w http.ResponseWriter, req *http.Request) {
	ctx, cancel := context.WithTimeout(req.Context(), 10*time.Second)
	defer cancel()
	q := req.URL.Query()
	if q.Has("sql") {
		writeErr(w, badRequest("SQL is not accepted"))
		return
	}
	root, rel, err := r.sqlitePath(req, q)
	if err != nil {
		writeErr(w, err)
		return
	}
	defer root.Close()
	files, err := inspectSQLite(root, rel)
	if err != nil {
		writeErr(w, err)
		return
	}
	data, err := files.query(ctx, func(conn *sql.Conn) (any, error) {
		switch req.URL.Path {
		case "/fs/sqlite/tables":
			return sqliteTables(ctx, conn)
		case "/fs/sqlite/schema":
			return sqliteSchema(ctx, conn, q.Get("table"))
		default:
			return sqliteRows(ctx, conn, q)
		}
	})
	var ae *apiError
	switch {
	case req.Context().Err() != nil:
		return
	case ctx.Err() != nil:
		writeErr(w, errf(http.StatusUnprocessableEntity, "sqlite_timeout", "SQLite query timed out"))
	case errors.As(err, &ae):
		writeErr(w, ae)
	case err != nil:
		writeErr(w, errf(http.StatusUnprocessableEntity, "sqlite_error", "cannot read SQLite database"))
	default:
		writeJSON(w, http.StatusOK, data)
	}
}

// 不执行视图和虚拟表里的计算，只浏览普通用户表。
const sqliteUserTables = `SELECT s.name FROM main.sqlite_schema AS s
	JOIN pragma_table_list() AS p ON p.schema='main' AND p.name=s.name
	WHERE s.type='table' AND p.type='table' AND s.name NOT GLOB 'sqlite_*'`

func sqliteTooLarge() error {
	return errf(http.StatusRequestEntityTooLarge, "too_large", "SQLite result too large")
}

func sqliteTables(ctx context.Context, conn *sql.Conn) (apigen.SQLiteTables, error) {
	out := apigen.SQLiteTables{Tables: []string{}}
	rows, err := conn.QueryContext(ctx, sqliteUserTables+" ORDER BY s.name")
	if err != nil {
		return out, err
	}
	defer rows.Close()
	budget := sqliteBudget
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return out, err
		}
		budget -= len(name) + 4
		if budget < 0 {
			return out, sqliteTooLarge()
		}
		out.Tables = append(out.Tables, name)
	}
	return out, rows.Err()
}

func sqliteSchema(ctx context.Context, conn *sql.Conn, table string) (apigen.SQLiteSchema, error) {
	var out apigen.SQLiteSchema
	if table == "" || strings.ContainsRune(table, 0) {
		return out, badRequest("invalid table name")
	}
	var name string
	err := conn.QueryRowContext(ctx, sqliteUserTables+" AND s.name=?", table).Scan(&name)
	if errors.Is(err, sql.ErrNoRows) {
		return out, errf(http.StatusNotFound, "table_not_found", "no such table")
	}
	if err != nil {
		return out, err
	}
	rows, err := conn.QueryContext(ctx, `SELECT name, type, "notnull", pk FROM pragma_table_xinfo(?, 'main') WHERE hidden != 1 ORDER BY cid`, name)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	budget := sqliteBudget
	for rows.Next() {
		var c apigen.SQLiteColumn
		if err := rows.Scan(&c.Name, &c.Type, &c.NotNull, &c.PrimaryKey); err != nil {
			return out, err
		}
		budget -= len(c.Name) + len(c.Type) + 64
		if budget < 0 {
			return out, sqliteTooLarge()
		}
		out.Columns = append(out.Columns, c)
	}
	return out, rows.Err()
}

func sqliteIdent(name string) string {
	return `"` + strings.ReplaceAll(name, `"`, `""`) + `"`
}

func sqliteRows(ctx context.Context, conn *sql.Conn, q url.Values) (apigen.SQLiteRows, error) {
	out := apigen.SQLiteRows{Rows: [][]*string{}}
	limit, offset := 100, int64(0)
	var err error
	if q.Has("limit") {
		limit, err = strconv.Atoi(q.Get("limit"))
		if err != nil || limit < 1 || limit > 500 {
			return out, badRequest("limit must be 1..500")
		}
	}
	if q.Has("offset") {
		offset, err = strconv.ParseInt(q.Get("offset"), 10, 64)
		if err != nil || offset < 0 {
			return out, badRequest("invalid offset")
		}
	}
	table := q.Get("table")
	schema, err := sqliteSchema(ctx, conn, table)
	if err != nil {
		return out, err
	}
	budget := sqliteBudget
	var stmt strings.Builder
	stmt.WriteString("SELECT ")
	for i, c := range schema.Columns {
		out.Columns = append(out.Columns, c.Name)
		budget -= len(c.Name) + 4
		if i != 0 {
			stmt.WriteString(", ")
		}
		// 在引擎内取 BLOB 长度，不把内容拷给驱动。文本先限字符数，再按 UTF-8 字节截断。
		fmt.Fprintf(&stmt, `CASE typeof(%[1]s) WHEN 'blob' THEN printf('<BLOB %%d 字节>', length(%[1]s)) WHEN 'text' THEN substr(%[1]s,1,4097) ELSE %[1]s END`, sqliteIdent(c.Name))
	}
	stmt.WriteString(" FROM main." + sqliteIdent(table))
	if q.Has("order") {
		order := q.Get("order")
		i := strings.LastIndexByte(order, ' ')
		if i < 0 || !slices.Contains(out.Columns, order[:i]) {
			return out, badRequest("invalid order column")
		}
		dir := strings.ToLower(order[i+1:])
		if dir != "asc" && dir != "desc" {
			return out, badRequest("invalid order direction")
		}
		stmt.WriteString(" ORDER BY " + sqliteIdent(order[:i]) + " " + dir)
	}
	stmt.WriteString(" LIMIT ? OFFSET ?")
	rows, err := conn.QueryContext(ctx, stmt.String(), limit+1, offset)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	dest := make([]any, len(out.Columns))
	for rows.Next() {
		if len(out.Rows) == limit {
			out.HasMore = true
			break
		}
		row := make([]*string, len(dest))
		for i := range dest {
			dest[i] = &row[i]
		}
		if err := rows.Scan(dest...); err != nil {
			return out, err
		}
		budget -= 2 + 5*len(row)
		for _, cell := range row {
			if cell != nil {
				*cell = strings.ToValidUTF8(*cell, "�")
				if len(*cell) > 4096 {
					*cell = truncateUTF8(*cell, 4096-len("…")) + "…"
				}
				budget -= len(*cell)
			}
		}
		if budget < 0 {
			if len(out.Rows) == 0 {
				return out, sqliteTooLarge()
			}
			out.HasMore = true
			break
		}
		out.Rows = append(out.Rows, row)
	}
	return out, rows.Err()
}
