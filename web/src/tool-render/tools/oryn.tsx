/**
 * Oryn 宿主工具（M9，协调对话里的 `create_thread` / `send_message` / `archive_thread` / `list_threads` /
 * `read_thread` / `set_schedule` / `list_schedules` / `get_stats` / `list_projects` / `list_spaces`；M19 加上全局助手的
 * `update_thread` / `abort_thread` / `set_thread_model` / `fork_thread` / `wake_thread` / `delete_thread` / `list_runners`，
 * 以及按需加载工具组的 `load_tools`，摘要行列出加载的组）。
 * 摘要行只用调用参数，读数是结果里的线程数；输入段是参数的 JSON 树，发出的消息与提示词单独按引文给出全文；
 * 输出段里 `details.threadIds` / `details.threads` / `details.thread` 指向的线程渲染成实时的 `ThreadCard`
 * （数据取线程索引），卡片只是补充：下面始终是原始结果（JSON 树，有卡片时深层先收起；`read_thread` 读到的消息
 * 在这里，M9 审查 W7）；出错时错误块。卡片超过 12 张时 `+N` 可展开其余。
 * `send_message` 一次发给多条线程（参数 `threads`）时只有这一张卡：读数写「发给 N 条线程」，有没发出的写「发给 N 条，M 条没发出」，输出段是逐条的送达情况，
 * 没发出的排在前面。
 * `details` 残缺或类型不对时一律当作没有。
 * 与 collab-web 移植来的渲染器不同，这一组只在 Oryn 里出现，可以直接用应用自己的组件。
 */
import { type ReactNode, useState } from "react";
import { useTranslation } from "react-i18next";
import { ThreadCard } from "../../components/space/ThreadCard";
import { parseTitleCard } from "../../lib/title";
import { useIndex } from "../../state/stores";
import { ArgsTree, parseJsonText, SmartResult } from "../generic";
import { Badge, Badges, ErrorBlock, JsonTree } from "../parts";
import type { ToolRenderer, ToolRenderProps } from "../types";
import {
	detailsRecord,
	isRecord,
	num,
	resultTextOf,
	str,
	truncate,
} from "../util";

/** 卡片先列这么多条（`list_threads` 可能有上百条），其余点 `+N` 展开。 */
const MAX_CARDS = 12;

/** 从 `details` 里收集线程 id：`threadIds[]`、`threads[].id`、`thread.id`，去重保序。 */
export function detailThreadIds(details: unknown): string[] {
	if (!details || typeof details !== "object") return [];
	const d = details as Record<string, unknown>;
	const out: string[] = [];
	const push = (v: unknown) => {
		if (typeof v === "string" && v !== "" && !out.includes(v)) out.push(v);
	};
	if (Array.isArray(d.threadIds)) for (const v of d.threadIds) push(v);
	if (Array.isArray(d.threads))
		for (const v of d.threads)
			if (v && typeof v === "object") push((v as Record<string, unknown>).id);
	if (d.thread && typeof d.thread === "object")
		push((d.thread as Record<string, unknown>).id);
	return out;
}

/** 批量发送的一条线程；`status` 在有结果之前为 null（取值见 `internal/coord/sendmany.go`）。 */
interface SendRow {
	id: string;
	note: string | null;
	status: string | null;
	error: string | null;
}

const SENT: Record<string, true> = {
	sent: true,
	waiting: true,
	already_sent: true,
	unconfirmed: true,
};

const unsent = (r: SendRow) => r.status !== null && !SENT[r.status];

/** 收下了，但不知道那条线程的 agent 读到没有。 */
const UNSURE = "unconfirmed";
const unsure = (r: SendRow) => r.status === UNSURE;

/** 单发的结果是没确认送达。 */
const singleUnsure = ({ name, result }: ToolRenderProps) =>
	name === "send_message" && detailsRecord(result)?.status === UNSURE;

/** 批量发送的各条线程（重复的只算一条），单发时为 null。一条都没发出去的结果是出错，各条的情况在正文的首行之后。 */
function sendRows({ name, args, result }: ToolRenderProps): SendRow[] | null {
	if (name !== "send_message" || !Array.isArray(args?.threads)) return null;
	const rows = new Map<string, SendRow>();
	for (const v of args.threads) {
		const id = isRecord(v) ? str(v.threadId)?.trim() : null;
		if (!id) continue;
		const note = str((v as Record<string, unknown>).note)?.trim() || null;
		const row = rows.get(id);
		if (!row) rows.set(id, { id, note, status: null, error: null });
		else row.note ??= note;
	}
	if (rows.size === 0) return null;
	const text = result?.isError ? resultTextOf(result) : "";
	const outcome = result?.isError
		? parseJsonText(text.slice(text.indexOf("\n") + 1))
		: detailsRecord(result);
	const list = isRecord(outcome) ? outcome.results : null;
	if (Array.isArray(list))
		for (const v of list) {
			const row = isRecord(v) && rows.get(str(v.threadId) ?? "");
			if (!row) continue;
			row.status = str((v as Record<string, unknown>).status);
			row.error = str((v as Record<string, unknown>).error) || null;
		}
	return [...rows.values()];
}

/** 一条线程的送达情况；不认识的错误显示原文。 */
function SendStatus({ row }: { row: SendRow }): ReactNode {
	const { t } = useTranslation();
	if (row.status === null) return null;
	const text = t(`toolRender.oryn.send.${row.status}`, {
		defaultValue: row.error ?? row.status,
	});
	if (unsure(row)) return <Badge tone="warn">{text}</Badge>;
	return unsent(row) ? (
		<Badge tone="err">{text}</Badge>
	) : (
		<span className="shrink-0 text-faint text-xs">{text}</span>
	);
}

function SendList({ rows }: { rows: SendRow[] }): ReactNode {
	return (
		<ul data-testid="oryn-tool-sends" className="tv-oryn-threads">
			{[
				...rows.filter(unsent),
				...rows.filter(unsure),
				...rows.filter((r) => !unsent(r) && !unsure(r)),
			].map((r) => (
				<li key={r.id}>
					<ThreadCard
						threadId={r.id}
						actions={<SendStatus row={r} />}
						note={r.note}
					/>
				</li>
			))}
		</ul>
	);
}

/** 线程 id 在摘要里显示成标题（索引里有时），否则原样。 */
function ThreadRef({ id }: { id: string }): ReactNode {
	const title = useIndex((s) => s.threads[id]?.title);
	const text = title ? parseTitleCard(title).text : "";
	return <span className="tv-path">{text || id}</span>;
}

function Text({
	value,
	max = 80,
}: {
	value: unknown;
	max?: number;
}): ReactNode {
	const s = str(value);
	return s ? <span>{truncate(s.replace(/\s+/g, " "), max)}</span> : null;
}

function Summary(props: ToolRenderProps): ReactNode {
	const { name, args, result } = props;
	const { t } = useTranslation();
	const a = args ?? {};
	const threadId = str(a.threadId);
	const to = threadId ?? (result && detailThreadIds(detailsRecord(result))[0]);
	const tags: string[] = [];
	switch (name) {
		case "create_thread":
			for (const k of ["project", "space", "runner", "orbType"] as const)
				if (str(a[k])) tags.push(str(a[k]) as string);
			return (
				<>
					<Text value={a.title ?? a.prompt} />
					<Badges items={tags} />
				</>
			);
		case "send_message":
			if (sendRows(props)) return <Text value={a.message} />;
			if (a.steer === true) tags.push("steer");
			// 发给另一个 Space 的协调者：结果里有对方的对话，答复时参数里没有收件方
			if (str(a.replyTo)) tags.push(t("oryn.exchange.reply"));
			if (a.needsReply === true) tags.push(t("oryn.exchange.needsReply"));
			return (
				<>
					{to ? (
						<ThreadRef id={to} />
					) : (
						str(a.space) && <span className="tv-path">{str(a.space)}</span>
					)}
					<span className="text-faint"> ← </span>
					<Text value={a.message} max={60} />
					<Badges items={tags} />
				</>
			);
		case "archive_thread":
			return (
				<>
					{threadId && <ThreadRef id={threadId} />}
					{a.outcome === "shipped" && (
						<Badges
							items={[
								<Badge key="shipped" tone="ok">
									{t("space.shipped")}
								</Badge>,
							]}
						/>
					)}
				</>
			);
		case "update_thread":
		case "abort_thread":
		case "wake_thread":
		case "delete_thread":
			for (const k of ["title", "space"] as const)
				if (str(a[k])) tags.push(str(a[k]) as string);
			if (a.pinned === true) tags.push("pinned");
			return (
				<>
					{threadId && <ThreadRef id={threadId} />}
					<Text value={a.reason} />
					<Badges items={tags} />
				</>
			);
		case "set_thread_model":
		case "fork_thread":
			for (const k of ["model", "thinkingLevel", "env"] as const)
				if (str(a[k])) tags.push(str(a[k]) as string);
			return (
				<>
					{threadId && <ThreadRef id={threadId} />}
					<Badges items={tags} />
				</>
			);
		case "read_thread":
			return (
				<>
					{threadId && <ThreadRef id={threadId} />}
					{num(a.tail) !== null && <Badges items={[`tail ${num(a.tail)}`]} />}
				</>
			);
		case "set_schedule": {
			for (const k of ["action", "mode", "kind"] as const)
				if (str(a[k])) tags.push(str(a[k]) as string);
			const spec =
				str(a.cron) ??
				str(a.every) ??
				(num(a.at) !== null ? String(a.at) : null);
			return (
				<>
					{str(a.name) ? (
						<Text value={a.name} />
					) : threadId ? (
						<ThreadRef id={threadId} />
					) : null}
					{spec && <span className="tv-path"> {spec}</span>}
					<Badges items={tags} />
				</>
			);
		}
		case "list_threads":
		case "list_schedules":
			for (const k of ["scope", "state", "project", "query"] as const)
				if (str(a[k])) tags.push(str(a[k]) as string);
			if (a.archived === true) tags.push("archived");
			return <Badges items={tags} />;
		case "list_spaces":
			if (a.includeArchived === true) tags.push("archived");
			return <Badges items={tags} />;
		case "get_stats":
			if (str(a.groupBy)) tags.push(str(a.groupBy) as string);
			return <Badges items={tags} />;
		case "load_tools":
			if (Array.isArray(a.groups))
				for (const g of a.groups) if (str(g)) tags.push(str(g) as string);
			return <Badges items={tags} />;
		default:
			return null;
	}
}

/** 右侧读数：结果里列出的线程数（列表类工具，或一次涉及多个线程时）；批量发送是发给几条（含没确认的）、几条没确认、几条没发出。 */
function Meta(props: ToolRenderProps): ReactNode {
	const { name, result } = props;
	const { t } = useTranslation();
	const sends = sendRows(props);
	if (sends) {
		// 整批被拒（参数不对等）：没有逐条的结果，不能写成发给了几条
		if (result?.isError && sends.every((r) => r.status === null)) return null;
		const failed = sends.filter(unsent).length;
		const unknown = sends.filter(unsure).length;
		const sent = sends.length - failed;
		const sep = t("toolRender.oryn.send.sep");
		return (
			<span className={unknown > 0 && failed > 0 ? "tv-send-both" : undefined}>
				{sent > 0 &&
					t(
						failed + unknown > 0
							? "toolRender.oryn.send.partTo"
							: "toolRender.oryn.send.to",
						{ count: sent },
					)}
				{unknown > 0 && (
					<>
						{sep}
						<span className="tv-meta-warn">
							{t("toolRender.oryn.send.unsure", { count: unknown })}
						</span>
					</>
				)}
				{failed > 0 && sent > 0 && sep}
				{failed > 0 && (
					<span className="tv-meta-err">
						{t("toolRender.oryn.send.failed", { count: failed })}
					</span>
				)}
			</span>
		);
	}
	if (!result || result.isError) return null;
	if (singleUnsure(props))
		return (
			<span className="tv-meta-warn">
				{t("toolRender.oryn.send.unconfirmed")}
			</span>
		);
	const n = detailThreadIds(detailsRecord(result)).length;
	return n > 1 || (n > 0 && name.startsWith("list_")) ? (
		<span>{t("toolRender.oryn.threads", { count: n })}</span>
	) : null;
}

/** 输入段：发出的消息、新线程的提示词按引文排版（全文），其余参数是 JSON 树；批量发送的线程在有结果之前列在这里。 */
function Input(props: ToolRenderProps): ReactNode {
	const { name, args } = props;
	const a = args ?? {};
	const sends = sendRows(props);
	const quoteKey =
		name === "send_message"
			? "message"
			: name === "create_thread" || name === "set_schedule"
				? "prompt"
				: null;
	const quote = quoteKey ? str(a[quoteKey]) : null;
	if (!quoteKey || quote === null) return <ArgsTree args={a} />;
	const rest: Record<string, unknown> = {};
	for (const k in a)
		if (k !== quoteKey && !(sends && k === "threads")) rest[k] = a[k];
	return (
		<>
			<ArgsTree args={rest} />
			<blockquote className="tv-oryn-quote tv-prose">{quote}</blockquote>
			{sends?.every((r) => r.status === null) && <SendList rows={sends} />}
		</>
	);
}

/** 有没发出或没确认的按警告显示，一条都没发出按失败。 */
function outcome(props: ToolRenderProps): "part" | "failed" | null {
	const sends = sendRows(props);
	if (!sends) return singleUnsure(props) ? "part" : null;
	if (sends.every(unsent)) return "failed";
	return sends.some((r) => unsent(r) || unsure(r)) ? "part" : null;
}

function Result(props: ToolRenderProps): ReactNode {
	const { t } = useTranslation();
	const [all, setAll] = useState(false);
	const { result } = props;
	if (!result) return null;
	const sends = sendRows(props);
	if (sends?.some((r) => r.status !== null))
		return (
			<>
				{/* 每条的原因写在各自那一行；限流是整批的事，原文说了还剩几条、多久之后能再发 */}
				{sends.some((r) => r.status === "rate_limited") && (
					<ErrorBlock text={resultTextOf(result).split("\n", 1)[0] ?? ""} />
				)}
				<SendList rows={sends} />
			</>
		);
	if (result.isError)
		return (
			<ErrorBlock
				text={resultTextOf(result).trim() || t("toolRender.generic.failed")}
			/>
		);
	const ids = detailThreadIds(detailsRecord(result));
	const shown = all ? ids : ids.slice(0, MAX_CARDS);
	const json = parseJsonText(resultTextOf(result));
	return (
		<>
			{ids.length > 0 && (
				<ul data-testid="oryn-tool-threads" className="tv-oryn-threads">
					{shown.map((id) => (
						<li key={id}>
							<ThreadCard threadId={id} />
						</li>
					))}
					{ids.length > shown.length && (
						<li>
							<button
								type="button"
								className="tv-expand"
								aria-label={t("tool.oryn.showAll", { n: ids.length })}
								onClick={() => setAll(true)}
							>
								+{ids.length - shown.length}
							</button>
						</li>
					)}
				</ul>
			)}
			{/* 卡片只是补充：原始结果始终在（read_thread 读到的消息只在这里）；有卡片时 JSON 先收起深层 */}
			{ids.length > 0 && json !== undefined ? (
				<JsonTree value={json} openDepth={1} />
			) : (
				<SmartResult result={result} />
			)}
		</>
	);
}

export const orynRenderer: ToolRenderer = {
	Summary,
	Meta,
	Input,
	Result,
	outcome,
};

/** 宿主工具名（与 `internal/coord/profile.go` 的 `Tool*` 常量一致）。 */
export const ORYN_TOOLS = [
	"create_thread",
	"send_message",
	"archive_thread",
	"list_threads",
	"read_thread",
	"set_schedule",
	"list_schedules",
	"get_stats",
	"list_projects",
	"list_spaces",
	"update_thread",
	"abort_thread",
	"set_thread_model",
	"fork_thread",
	"wake_thread",
	"delete_thread",
	"list_runners",
	"load_tools",
] as const;
