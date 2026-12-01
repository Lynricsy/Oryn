/**
 * 正文里的后台任务 / 子 agent 提及（与 omp 的 fleet marks 同一约定）：助手回复里整词出现的已知任务 id（`bg_3`）
 * 或子 agent 名，渲染成带状态的芯片，点开它的详情。只看已结束的正文（流式中不扫）；反引号里的按代码显示。
 * 线程页经 `FleetContext` 提供本线程的已知名字与打开方式；分享页、对话框里的转录不提供，正文照常显示。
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

export interface FleetItem {
	kind: "job" | "agent";
	status: FleetStatus;
	/** 只剩存档的子 agent：打开对话框时指定的存档文件。 */
	file?: string;
}

export interface Fleet {
	/** 名字 → 状态；同内容时引用不变。 */
	items: ReadonlyMap<string, FleetItem>;
	open(name: string, item: FleetItem): void;
}

export const FleetContext = createContext<Fleet | null>(null);

/** 短于此的名字读起来像普通词，不当提及（与 omp 一致）。 */
const MIN_NAME = 3;

function wordAt(text: string, at: number, len: number): boolean {
	const before = at > 0 ? text[at - 1] : " ";
	const after = text[at + len] ?? " ";
	return !/[\w-]/.test(before ?? " ") && !/[\w-]/.test(after);
}

/** 正文里整词出现的已知名字（粗筛；代码、链接里的由 Markdown 插件排除）。 */
export function fleetNamesIn(
	text: string,
	items: ReadonlyMap<string, FleetItem>,
): string[] {
	const out: string[] = [];
	for (const name of items.keys()) {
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

function FleetChip({
	name,
	item,
	fleet,
}: {
	name: string;
	item: FleetItem;
	fleet: Fleet;
}): ReactNode {
	const { t } = useTranslation();
	const icon = STATUS_ICON[item.status];
	const label = t(`transcript.fleet.${item.kind}`, {
		name,
		status: t(`transcript.fleet.${item.status}`),
	});
	return (
		<button
			type="button"
			data-testid="fleet-chip"
			data-status={item.status}
			title={label}
			aria-label={label}
			onClick={() => fleet.open(name, item)}
			className={`mx-0.5 inline-flex items-center gap-1 rounded-md border px-1.5 align-baseline font-medium font-mono text-[0.85em] leading-5 transition-colors duration-150 hover:brightness-95 ${STATUS_TONE[item.status]}`}
		>
			{icon && (
				<Icon
					name={icon}
					size={12}
					aria-hidden
					className={item.status === "running" ? "animate-spin" : undefined}
				/>
			)}
			{name}
		</button>
	);
}

/** 一段已结束的正文要换成芯片的提及；没有线程 fleet、流式中或没提到任何名字时为 undefined。 */
export function useFleetMentions(
	text: string,
	streaming: boolean,
): MarkdownMentions | undefined {
	const fleet = useContext(FleetContext);
	return useMemo(() => {
		if (!fleet || streaming) return undefined;
		const names = fleetNamesIn(text, fleet.items);
		if (names.length === 0) return undefined;
		return {
			names,
			render: (name: string) => {
				const item = fleet.items.get(name);
				return item ? (
					<FleetChip name={name} item={item} fleet={fleet} />
				) : (
					name
				);
			},
		};
	}, [fleet, text, streaming]);
}
