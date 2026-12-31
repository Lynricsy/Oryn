/**
 * 手机输入坞收着时的零件：`FoldedLead` 是往上翻历史时各节收成的那一行；`LineReadout` 是一行输入框里的模型标与上下文圆环
 * （其余读数展开后在页脚看）。
 */
import { type ReactNode, type RefObject, useId } from "react";
import { useTranslation } from "react-i18next";
import { compactionHint } from "../../lib/compaction-boundaries";
import { isThreadBusy } from "../../state/actions";
import { useThread } from "../../state/stores";
import { dockPendingUi } from "../../state/thread-reducer";
import { usePendingResizeCount } from "../thread/OrbResize";
import { Ring, thresholdTone } from "../ui/data";
import { Icon } from "../ui/icons";
import { ModelLogo } from "../ui/ModelLogo";
import { Spinner } from "../ui/primitives";
import { useModelName } from "./ComposerMeta";
import { useDockNotes } from "./DockPill";
import {
	usePendingCompaction,
	usePendingCompactionSync,
} from "./PendingCompaction";
import { usePromptCache } from "./PromptCacheReadout";

/** 折起的那一行：最要紧的一件事 + 是否在跑；什么都没有时不占地方。点它铺开。 */
export function FoldedLead({
	threadId,
	bodyRef,
	onUnfold,
}: {
	threadId: string;
	/** 各节所在的容器 */
	bodyRef: RefObject<HTMLElement | null>;
	onUnfold: () => void;
}): ReactNode {
	const { t } = useTranslation();
	// 视图的阻塞请求（M33）在转录里作答，不算输入坞里「待你处理」的事
	const pending =
		useThread(threadId, (s) => dockPendingUi(s).length) +
		usePendingResizeCount(threadId);
	const plan = useThread(threadId, (s) => s.planProposal !== null);
	const busy = useThread(threadId, isThreadBusy);
	const notes = useDockNotes(bodyRef);
	const yours =
		pending > 0
			? t("dockPill.pending", { count: pending })
			: plan
				? t("dockPill.plan")
				: undefined;
	if (!yours && notes.count === 0 && !busy) return null;
	const tone = yours
		? ["text-accent-ink", "bg-accent"]
		: notes.err
			? ["text-err", "bg-err"]
			: ["text-warn-ink", "bg-warn"];
	const running = busy && (
		<span className="inline-flex shrink-0 items-center gap-1.5 font-medium text-fg">
			<Spinner size={11} />
			{t("dockPill.working")}
		</span>
	);
	// 只在跑、没有要展开的内容：一句状态，不做成按钮
	if (!yours && notes.count === 0)
		return (
			<div
				role="status"
				data-testid="dock-lead"
				className="flex h-9 items-center px-4 text-xs"
			>
				{running}
			</div>
		);
	return (
		<button
			type="button"
			data-testid="dock-lead"
			aria-expanded={false}
			className="flex h-9 w-full items-center gap-3 px-4 text-xs outline-offset-[-2px]"
			onClick={onUnfold}
		>
			<span
				className={`inline-flex min-w-0 items-center gap-1.5 truncate font-semibold ${tone[0]}`}
			>
				<span
					aria-hidden
					className={`h-2 w-2 shrink-0 rounded-full ${tone[1]}`}
				/>
				{yours ?? t("dockPill.notes", { count: notes.count })}
			</span>
			{running}
			<span className="flex-1" />
			<Icon
				name="chevronUp"
				size={13}
				weight="bold"
				aria-hidden
				className="shrink-0 text-muted"
			/>
		</button>
	);
}

/** 一行输入框里的读数：模型标 + 上下文圆环。点它展开，看全部读数、换模型。 */
export function LineReadout({
	threadId,
	drafting,
	onOpen,
}: {
	threadId: string;
	drafting: boolean;
	onOpen: () => void;
}): ReactNode {
	const { t } = useTranslation();
	const id = useId();
	const ctx = useThread(threadId, (s) => s.state?.contextUsage);
	const bounds = useThread(threadId, (s) => s.state?.compactionBoundaries);
	usePendingCompactionSync(threadId, usePromptCache(threadId).status, drafting);
	const compacting = usePendingCompaction(threadId);
	const { model, name } = useModelName(threadId);
	const pct = ctx ? Math.round(ctx.percent) : null;
	return (
		<button
			type="button"
			data-testid="line-readout"
			aria-label={t("composerLine.open")}
			aria-describedby={id}
			className="tap inline-flex h-8 shrink-0 items-center gap-1.5 rounded-full px-1.5 text-muted"
			onClick={onOpen}
		>
			<ModelLogo provider={model?.provider} model={model?.id} size={16} />
			{pct !== null && (
				<Ring
					value={pct}
					size={13}
					tone={thresholdTone(pct)}
					label={t("status.context", { pct })}
				/>
			)}
			{compacting && (
				<Icon
					name="compress"
					size={12}
					aria-hidden
					className="text-accent-ink"
				/>
			)}
			<span id={id} className="sr-only">
				{[
					name,
					pct === null ? "" : t("status.context", { pct }),
					compactionHint(t, bounds),
					compacting
						? t("pendingCompaction.label", {
								method: t(`pendingCompaction.method.${compacting.method}`),
							})
						: "",
				]
					.filter(Boolean)
					.join(" · ")}
			</span>
		</button>
	);
}
