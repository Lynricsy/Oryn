/**
 * 每次提问的结果：改了哪些文件、增减几行、做完没有。「我的提问」和滚动条的预览小卡共用。
 * 文件来自对话目录（工具记录）；行数来自工作区快照，拿不到（环境睡着、没有快照）就只写文件。
 */
import { type UseQueryResult, useQuery } from "@tanstack/react-query";
import type { ReactNode } from "react";
import { useTranslation } from "react-i18next";
import { api, type Schemas, unwrap } from "../../api/client";
import { formatCount } from "../../lib/format";
import type { GitTurn } from "../changes/git";
import { useTurnLines } from "../changes/turn-undo";
import { FileTypeIcon } from "../ui/FileTypeIcon";
import { Icon } from "../ui/icons";
import "./asks.css";
import type { OutlineTurn } from "./turn-rail";

/** 哪一份转录的哪条分支 */
export interface AskSource {
	threadId: string;
	version: string;
}

export function useAskOutline(
	{ threadId, version }: AskSource,
	options?: { enabled: boolean; staleTime: number },
): UseQueryResult<Schemas["ThreadOutline"]> {
	return useQuery({
		queryKey: ["thread-questions", threadId, version],
		queryFn: ({ signal }) =>
			unwrap<Schemas["ThreadOutline"]>(
				api.GET("/api/v1/threads/{id}/outline", {
					params: { path: { id: threadId } },
					signal,
				}),
			),
		gcTime: 0,
		...options,
	});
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
