/**
 * SQLite 只读浏览：表列表（窄屏在上方横排，宽屏在左侧）+ 字段列表 + 分页网格。
 * 查询在 orb 里执行，每次只取一页，不下载数据库。换表、翻页、卸载都取消上一个请求，迟到的结果不写入状态。
 * NULL 显示为浅色斜体；超长文本与 BLOB 按接口返回的截断文本、占位显示。
 */
import { type ReactNode, useCallback, useEffect, useState } from "react";
import { useTranslation } from "react-i18next";
import { ApiError } from "../../../api/client";
import type { SqliteReader } from "../../../lib/file-source";
import { Icon } from "../../ui/icons";
import { Button, IconButton } from "../../ui/primitives";
import { LoadError, Skeleton } from "../../ui/QueryState";
import { DataGrid, MAX_GRID_COLS } from "./DataGrid";
import { PreviewNote } from "./PreviewNote";

const PAGE_ROWS = 100;

interface Read<T> {
	data?: T;
	error?: unknown;
	retry(): void;
}

/** 执行 `read`（须用 `useCallback` 固定）；它一变就取消上一次并重读，读到之前 `data` 与 `error` 都为空。 */
function useRead<T>(read: (signal: AbortSignal) => Promise<T>): Read<T> {
	const [attempt, setAttempt] = useState(0);
	const [result, setResult] = useState<{
		read: (signal: AbortSignal) => Promise<T>;
		attempt: number;
		data?: T;
		error?: unknown;
	} | null>(null);
	useEffect(() => {
		const ctl = new AbortController();
		read(ctl.signal).then(
			(data) => !ctl.signal.aborted && setResult({ read, attempt, data }),
			(error) => !ctl.signal.aborted && setResult({ read, attempt, error }),
		);
		return () => ctl.abort();
	}, [read, attempt]);
	const current =
		result?.read === read && result.attempt === attempt ? result : null;
	return {
		data: current?.data,
		error: current?.error,
		retry: () => setAttempt((n) => n + 1),
	};
}

function ReadError({
	error,
	onRetry,
}: {
	error: unknown;
	onRetry(): void;
}): ReactNode {
	const { t } = useTranslation();
	const code = error instanceof ApiError ? error.code : "";
	const note =
		code === "sqlite_busy"
			? t("files.preview.sqlite.busy")
			: code === "orb_not_ready"
				? t("files.preview.sqlite.noOrb")
				: code === "orbd_outdated"
					? t("files.outdated")
					: null;
	if (!note)
		return (
			<div className="p-3">
				<LoadError query={{ error, isFetching: false, refetch: onRetry }} />
			</div>
		);
	return (
		<div className="flex flex-col items-start gap-2 p-3 text-sm">
			<p role="alert" className="flex items-start gap-1.5 text-warn">
				<Icon name="alert" size={13} className="mt-[3px] shrink-0" />
				{note}
			</p>
			<Button size="sm" onClick={onRetry}>
				{t("files.retry")}
			</Button>
		</div>
	);
}

/** 一张表；换表由调用方以表名作 `key` 重建，页码随之回到第一页。 */
function TableView({
	reader,
	path,
	table,
}: {
	reader: SqliteReader;
	path: string;
	table: string;
}): ReactNode {
	const { t } = useTranslation();
	// 一页可能因大小限制提前结束，页的起点不是固定步长：记下走过的每个起点供「上一页」用
	const [starts, setStarts] = useState([0]);
	const offset = starts[starts.length - 1] ?? 0;
	const schema = useRead(
		useCallback((s) => reader.schema(path, table, s), [reader, path, table]),
	);
	const page = useRead(
		useCallback(
			(s) => reader.rows(path, { table, limit: PAGE_ROWS, offset }, s),
			[reader, path, table, offset],
		),
	);
	const retry = () => {
		if (schema.error) schema.retry();
		page.retry();
	};
	const rows = page.data;
	return (
		<div className="flex min-h-0 min-w-0 flex-1 flex-col">
			{schema.data && (
				<ul
					aria-label={t("files.preview.sqlite.fields")}
					className="flex max-h-24 shrink-0 flex-wrap gap-x-3 gap-y-1 overflow-y-auto border-border border-b px-3 py-1.5 font-mono text-xs"
				>
					{schema.data.map((c) => (
						<li key={c.name} className="flex min-w-0 items-baseline gap-1">
							<span className="min-w-0 truncate" title={c.name}>
								{c.name}
							</span>
							{c.type && <span className="text-faint">{c.type}</span>}
							{c.primaryKey > 0 && (
								<span
									className="text-2xs text-accent"
									title={t("files.preview.sqlite.primaryKey")}
								>
									PK
								</span>
							)}
							{c.notNull && (
								<span className="text-2xs text-faint">NOT NULL</span>
							)}
						</li>
					))}
				</ul>
			)}
			{schema.error && !page.error ? (
				<ReadError error={schema.error} onRetry={schema.retry} />
			) : null}
			{rows && rows.columns.length > MAX_GRID_COLS && (
				<PreviewNote>
					{t("files.preview.sqlite.columnsCapped", {
						n: MAX_GRID_COLS,
						total: rows.columns.length,
					})}
				</PreviewNote>
			)}
			<div className="min-h-0 flex-1">
				{page.error ? (
					<ReadError error={page.error} onRetry={retry} />
				) : !rows ? (
					<div className="p-3">
						<Skeleton variant="block" height={240} />
					</div>
				) : rows.rows.length === 0 ? (
					<p className="p-3 text-faint text-sm">
						{t("files.preview.sqlite.noRows")}
					</p>
				) : (
					<DataGrid
						// 换页回到左上角
						key={offset}
						rows={rows.rows}
						columns={rows.columns}
						startRow={offset}
					/>
				)}
			</div>
			<div className="flex shrink-0 items-center gap-1 border-border border-t px-2 py-1 text-muted text-xs">
				<span className="min-w-0 flex-1 truncate tabular-nums">
					{rows && rows.rows.length > 0
						? t("files.preview.sqlite.range", {
								from: offset + 1,
								to: offset + rows.rows.length,
							})
						: null}
				</span>
				<IconButton
					icon="chevronLeft"
					label={t("files.preview.prevPage")}
					disabled={starts.length === 1}
					onClick={() => setStarts(starts.slice(0, -1))}
				/>
				<IconButton
					icon="chevronRight"
					label={t("files.preview.nextPage")}
					disabled={!rows?.hasMore}
					onClick={() =>
						rows && setStarts([...starts, offset + rows.rows.length])
					}
				/>
			</div>
		</div>
	);
}

export default function SqlitePreview({
	reader,
	path,
}: {
	reader: SqliteReader;
	path: string;
}): ReactNode {
	const { t } = useTranslation();
	const [picked, setPicked] = useState<string | null>(null);
	const tables = useRead(
		useCallback((s) => reader.tables(path, s), [reader, path]),
	);
	if (tables.error)
		return <ReadError error={tables.error} onRetry={tables.retry} />;
	if (!tables.data)
		return (
			<div className="p-3">
				<Skeleton variant="block" height={320} />
			</div>
		);
	const names = tables.data;
	const active = picked !== null && names.includes(picked) ? picked : names[0];
	if (active === undefined)
		return (
			<p className="p-3 text-faint text-sm">
				{t("files.preview.sqlite.noTables")}
			</p>
		);
	return (
		<div className="@container h-full">
			<div className="flex h-full min-h-0 flex-col @lg:flex-row">
				<nav
					aria-label={t("files.preview.sqlite.tables")}
					className="flex shrink-0 gap-0.5 overflow-auto border-border border-b p-1.5 @lg:w-44 @lg:flex-col @lg:border-r @lg:border-b-0"
				>
					{names.map((name) => (
						<button
							key={name}
							type="button"
							aria-current={name === active ? "true" : undefined}
							title={name}
							className={`flex max-w-48 shrink-0 items-center gap-1.5 rounded-md px-2 py-1.5 text-left text-xs hover:bg-hover @lg:max-w-none ${name === active ? "bg-hover font-medium text-fg" : "text-muted"}`}
							onClick={() => setPicked(name)}
						>
							<Icon name="database" size={13} className="shrink-0" />
							<span className="min-w-0 truncate font-mono">{name}</span>
						</button>
					))}
				</nav>
				<TableView key={active} reader={reader} path={path} table={active} />
			</div>
		</div>
	);
}
