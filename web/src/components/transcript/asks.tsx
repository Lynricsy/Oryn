/**
 * 每次提问的结果：改了哪些文件、增减几行、做完没有。「我的提问」和滚动条的预览小卡共用。
 * 文件来自对话目录（工具记录）；行数来自工作区快照，拿不到（环境睡着、没有快照）就只写文件。
 */
import { type UseQueryResult, useQuery } from "@tanstack/react-query";
import { type ReactNode, useEffect, useRef } from "react";
import { useTranslation } from "react-i18next";
import { api, type Schemas, unwrap } from "../../api/client";
import { formatCount } from "../../lib/format";
import type { GitTurn } from "../changes/git";
import { useTurnLines } from "../changes/turn-undo";
import { FileTypeIcon } from "../ui/FileTypeIcon";
import { Icon } from "../ui/icons";
import { Spinner } from "../ui/primitives";
import "./asks.css";
import type { OutlineTurn } from "./turn-rail";

/** 哪一份转录的哪条分支 */
export interface AskSource {
	threadId: string;
	version: string;
	/** 做到哪了：停下来、又发了一问才换，agent 干活时不变。换了就重取一次（要扫一遍整条对话，不能跟着每条消息取） */
	settled: string;
	/** 最后一问还在做 */
	live: boolean;
}

type Asks = Schemas["ThreadOutline"] & {
	/** 取的时候做到哪了 */
	settled: string;
};

/**
 * 每一问的结果。`doing` 是还在做的那一问的序号：刚停下、新结果还没取到时仍算在做，免得先闪一下旧的。
 * 重取失败时留着已有的。
 */
export function useAskOutline(
	source: AskSource | undefined,
	enabled = true,
): UseQueryResult<Asks> & { doing: number | undefined } {
	const { threadId = "", version = "", settled = "", live } = source ?? {};
	const now = useRef(settled);
	now.current = settled;
	const on = enabled && source !== undefined;
	const query = useQuery({
		queryKey: ["thread-questions", threadId, version],
		queryFn: async ({ signal }): Promise<Asks> => {
			const at = now.current;
			const got = await unwrap<Schemas["ThreadOutline"]>(
				api.GET("/api/v1/threads/{id}/outline", {
					params: { path: { id: threadId } },
					signal,
				}),
			);
			return { ...got, settled: at };
		},
		enabled: on,
		staleTime: Number.POSITIVE_INFINITY,
		gcTime: 0,
	});
	const { data, isError, refetch } = query;
	const old = data !== undefined && data.settled !== settled;
	// biome-ignore lint/correctness/useExhaustiveDependencies: 每次做到新的地方只取一次，失败了等下一次
	useEffect(() => {
		if (on && old) void refetch();
	}, [on, old, settled, refetch]);
	return {
		...query,
		doing: live || (old && !isError) ? data?.turns.at(-1)?.seq : undefined,
	};
}

/**
 * 哪几问能写行数：改动全在它自己那一轮。之后、到下一问之前，后台任务或定时又动过文件的不写：
 * 几段净改动加起来不等于最后的差别。
 */
export function soloTurns(
	asks: readonly OutlineTurn[],
	turns: readonly GitTurn[],
): Set<string> {
	const ids = new Set(asks.map((x) => x.entryId));
	const out = new Set<string>();
	let at = "";
	for (const { turn, repos } of turns) {
		const clean = repos.every((r) => !r.reason);
		const changed = repos.some((r) => r.files > 0);
		if (ids.has(turn)) {
			at = turn;
			if (clean && changed) out.add(turn);
		} else if (!clean || changed) out.delete(at);
	}
	return out;
}

const baseName = (path: string) => path.slice(path.lastIndexOf("/") + 1);
const ICONS = 3;

/** 改了什么：一个文件写名字，几个写数量；只在有改动时用。行数后到，行高不变。 */
export function AskFiles({
	threadId,
	turn,
	count: counting,
}: {
	threadId: string;
	turn: OutlineTurn;
	/** 要不要去数行数；为假时只用数过的 */
	count: boolean;
}): ReactNode {
	const { t } = useTranslation();
	const repos = useTurnLines(threadId, turn.entryId, counting)?.repos ?? [];
	const counted = repos.filter((r) => r.additions !== undefined);
	const sum = (n: (r: (typeof counted)[number]) => number | undefined) =>
		counted.reduce((all, r) => all + (n(r) ?? 0), 0);
	const added = sum((r) => r.additions);
	const deleted = sum((r) => r.deletions);
	const paths = counted.length
		? counted.flatMap((r) => r.paths ?? [])
		: (turn.paths ?? []);
	const files = counted.length ? sum((r) => r.files) : (turn.files ?? 0);
	return (
		<span className="flex h-5 min-w-0 items-center gap-1.5 text-muted text-xs">
			{paths.length > 0 && (
				<span className="ask-icons flex shrink-0">
					{paths.slice(0, ICONS).map((p) => (
						<span key={p}>
							<FileTypeIcon name={baseName(p)} size={14} />
						</span>
					))}
				</span>
			)}
			<span className="truncate">
				{files === 1 && paths[0]
					? baseName(paths[0])
					: files > 0
						? t("transcript.questions.files", { count: files })
						: t("transcript.questions.edited")}
			</span>
			<span className="flex shrink-0 gap-1.5 font-mono text-2xs tabular-nums">
				{added > 0 && (
					<span className="text-ok">{`+${formatCount(added)}`}</span>
				)}
				{deleted > 0 && (
					<span className="text-err">{`−${formatCount(deleted)}`}</span>
				)}
			</span>
		</span>
	);
}

/** 还在做 */
export function AskDoing(): ReactNode {
	const { t } = useTranslation();
	return (
		<span className="flex h-5 w-fit items-center gap-1.5 rounded-full bg-active px-2 font-medium text-muted text-xs">
			<Spinner size={10} />
			{t("transcript.questions.doing")}
		</span>
	);
}

/** 没做完：带底色的标签，后面跟原因 */
export function AskStopped({
	why,
}: {
	why: OutlineTurn["stopped"] | undefined;
}): ReactNode {
	const { t } = useTranslation();
	return (
		<span className="flex shrink-0 items-center gap-1.5 text-muted text-xs">
			<span className="inline-flex h-5 items-center gap-1 rounded-full bg-err/12 px-2 font-medium text-err">
				<Icon name="stop" size={10} />
				{t("transcript.rail.stopped")}
			</span>
			{why && t(`transcript.questions.why.${why}`)}
		</span>
	);
}
