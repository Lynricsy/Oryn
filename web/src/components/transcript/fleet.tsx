/**
 * 正文里的后台任务 / 子 agent 提及（与 omp 的 fleet marks 同一约定）：助手回复里整词出现的已知任务 id（`bg_3`）
 * 或子 agent 名，渲染成带状态的芯片，点开它的详情。只看已结束的正文（流式中不扫）；反引号里的按代码显示。
 * 线程页经 `FleetContext` 提供本线程的已知名字与打开方式；分享页、对话框里的转录不提供，正文照常显示。
 *
 * 同一个名字可能对应多次运行：Core 重启后会复用 `bg_N`，较早主会话的存档里也可能有同名子 agent。
 * 提及按回复时间定到那一刻已启动的最近一次任务运行；定不下来（缺时间戳、回复早于所有运行、同名子 agent）时保留纯文本，
 * 免得点旧回复打开、甚至停止后来另一次运行。
 */
import { createContext, type ReactNode, useContext, useMemo } from "react";
import { useTranslation } from "react-i18next";
import type { MarkdownMentions } from "../markdown/Markdown";
import { Icon, type IconName } from "../ui/icons";

/** 芯片状态：`ended` = 已不在运行、但不知道结局（任务结果被别处消费、Core 重启丢了它，或只剩存档的子 agent）。 */
export type FleetStatus =
	| "running"
	| "queued"
	| "done"
	| "failed"
	| "stopped"
	| "ended";

/** 一个名字的一次运行。 */
export interface FleetRun {
	status: FleetStatus;
	/** 任务：这次运行的键（`bg_1`、复用后的 `bg_1#2`），打开对话框时原样带上。 */
	key?: string;
	/** 任务：启动时刻（毫秒）。 */
	startedAt?: number;
	/** 只剩存档的子 agent：打开对话框时指定的存档文件。 */
	file?: string;
}

export interface FleetItem {
	kind: "job" | "agent";
	/** 按启动顺序（早的在前）。 */
	runs: readonly FleetRun[];
}

export interface Fleet {
	/** 名字 → 各次运行；同内容时引用不变。 */
	items: ReadonlyMap<string, FleetItem>;
	open(name: string, kind: FleetItem["kind"], run: FleetRun): void;
}

export const FleetContext = createContext<Fleet | null>(null);

/** 短于此的名字读起来像普通词，不当提及（与 omp 一致）。 */
const MIN_NAME = 3;

/**
 * 时刻 `at`（回复时间，毫秒）的一次提及指的是哪次运行：只有一次时就是它；任务有多次时取 `at` 之前启动的最近一次，
 * 任何一次缺启动时刻、`at` 未知或早于所有运行时定不下来；同名子 agent 有多行时也定不下来。
 */
export function resolveRun(
	item: FleetItem,
	at: number | undefined,
): FleetRun | undefined {
	const { runs } = item;
	if (runs.length === 1) return runs[0];
	if (item.kind !== "job" || at === undefined) return undefined;
	let hit: FleetRun | undefined;
	for (const run of runs) {
		if (run.startedAt === undefined) return undefined;
		if (run.startedAt <= at) hit = run;
	}
	return hit;
}

function wordAt(text: string, at: number, len: number): boolean {
	const before = at > 0 ? text[at - 1] : " ";
	const after = text[at + len] ?? " ";
	return !/[\w-]/.test(before ?? " ") && !/[\w-]/.test(after);
}

/** 正文里整词出现的名字（粗筛；代码、链接里的由 Markdown 插件排除）。 */
export function fleetNamesIn(text: string, names: Iterable<string>): string[] {
	const out: string[] = [];
	for (const name of names) {
		if (name.length < MIN_NAME) continue;
		for (
			let at = text.indexOf(name);
			at !== -1;
			at = text.indexOf(name, at + 1)
		)
			if (wordAt(text, at, name.length)) {
				out.push(name);
				break;
			}
	}
	return out;
}

const STATUS_ICON: Record<FleetStatus, IconName | null> = {
	running: "circleHalf",
	queued: "circle",
	done: "check",
	failed: "alert",
	stopped: "stop",
	ended: null,
};

const STATUS_TONE: Record<FleetStatus, string> = {
	running: "border-accent/35 bg-accent-soft/60 text-accent-ink",
	queued: "border-border bg-panel text-muted",
	done: "border-ok/30 bg-ok/10 text-ok",
	failed: "border-err/30 bg-err/10 text-err",
	stopped: "border-border bg-panel text-muted",
	ended: "border-border bg-panel text-muted",
};

export function FleetChip({
	name,
	kind,
	run,
	fleet,
}: {
	name: string;
	kind: FleetItem["kind"];
	run: FleetRun;
	fleet: Fleet;
}): ReactNode {
	const { t } = useTranslation();
	const icon = STATUS_ICON[run.status];
	const label = t(`transcript.fleet.${kind}`, {
		name,
		status: t(`transcript.fleet.${run.status}`),
	});
	return (
		<button
			type="button"
			data-testid="fleet-chip"
			data-status={run.status}
			title={label}
			aria-label={label}
			onClick={() => fleet.open(name, kind, run)}
			className={`mx-0.5 inline-flex items-center gap-1 rounded-md border px-1.5 align-baseline font-medium font-mono text-[0.85em] leading-5 transition-colors duration-150 hover:brightness-95 ${STATUS_TONE[run.status]}`}
		>
			{icon && (
				<Icon
					name={icon}
					size={12}
					aria-hidden
					className={run.status === "running" ? "animate-spin" : undefined}
				/>
			)}
			{name}
		</button>
	);
}

/**
 * 一段已结束的正文要换成芯片的提及（`at`：所在回复的时间，用来定到哪次运行）；没有线程 fleet、流式中、
 * 或没提到任何能定下运行的名字时为 undefined。
 */
export function useFleetMentions(
	text: string,
	streaming: boolean,
	at: number | undefined,
): MarkdownMentions | undefined {
	const fleet = useContext(FleetContext);
	return useMemo(() => {
		if (!fleet || streaming) return undefined;
		const hits = new Map<string, { kind: FleetItem["kind"]; run: FleetRun }>();
		for (const name of fleetNamesIn(text, fleet.items.keys())) {
			const item = fleet.items.get(name);
			const run = item ? resolveRun(item, at) : undefined;
			if (item && run) hits.set(name, { kind: item.kind, run });
		}
		if (hits.size === 0) return undefined;
		return {
			names: [...hits.keys()],
			render: (name: string) => {
				const hit = hits.get(name);
				return hit ? (
					<FleetChip name={name} kind={hit.kind} run={hit.run} fleet={fleet} />
				) : (
					name
				);
			},
		};
	}, [fleet, text, streaming, at]);
}
