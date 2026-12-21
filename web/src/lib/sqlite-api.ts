import { api, type Schemas, unwrap } from "../api/client";
import type { operations } from "../api/schema";

export type SQLiteTables = Schemas["SQLiteTables"];
export type SQLiteSchema = Schemas["SQLiteSchema"];
export type SQLiteColumn = Schemas["SQLiteColumn"];
export type SQLiteRows = Schemas["SQLiteRows"];

// 根目录和关联仓库挂载名不能同时指定；均省略时使用工作目录。
type SQLiteScope = { root?: never } | { mount?: never };
export type SQLiteTablesQuery =
	operations["listOrbSQLiteTables"]["parameters"]["query"] & SQLiteScope;
export type SQLiteSchemaQuery =
	operations["getOrbSQLiteSchema"]["parameters"]["query"] & SQLiteScope;
export type SQLiteRowsQuery =
	operations["getOrbSQLiteRows"]["parameters"]["query"] & SQLiteScope;

export function sqliteTables(
	orbId: string,
	query: SQLiteTablesQuery,
	signal?: AbortSignal,
): Promise<SQLiteTables> {
	return unwrap(
		api.GET("/api/v1/orbs/{id}/fs/sqlite/tables", {
			params: { path: { id: orbId }, query },
			signal,
		}),
	);
}

export function sqliteSchema(
	orbId: string,
	query: SQLiteSchemaQuery,
	signal?: AbortSignal,
): Promise<SQLiteSchema> {
	return unwrap(
		api.GET("/api/v1/orbs/{id}/fs/sqlite/schema", {
			params: { path: { id: orbId }, query },
			signal,
		}),
	);
}

/** 结果可能提前截断；hasMore 时按实际返回的 rows.length 递增 offset。 */
export function sqliteRows(
	orbId: string,
	query: SQLiteRowsQuery,
	signal?: AbortSignal,
): Promise<SQLiteRows> {
	return unwrap(
		api.GET("/api/v1/orbs/{id}/fs/sqlite/rows", {
			params: { path: { id: orbId }, query },
			signal,
		}),
	);
}
