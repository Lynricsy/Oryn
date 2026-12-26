/**
 * 输入坞里等主人处理的请求。只有一件时就是那张卡；几件一起等时左边列出全部、右边专心看一件（窄处列表收成一行，点开再选）。
 *
 * - 选中的按 id 记：别的件先被处理掉、又来了新的，都不会把正在看的换走。它自己处理完才移到下一件。
 * - 卡片始终挂在同一层：从一件变成几件时不重建，写了一半的说明、停在第二步的确认都还在；换到另一件才重新开始，按钮重新防误触。
 * - 这里只管看哪一件，不能批准，也没有成批处理。
 */
import type { TFunction } from "i18next";
import {
	type KeyboardEvent,
	type ReactNode,
	useLayoutEffect,
	useRef,
	useState,
} from "react";
import { useTranslation } from "react-i18next";
import { confirmLevel, parseConfirmCard } from "../../lib/confirm-card";
import { gateLevel, parseGateCard } from "../../lib/gate-card";
import {
	type ApprovalLevel,
	parseToolApproval,
	type ToolApproval,
} from "../../lib/tool-approval";
import type { ExtensionUiRequest } from "../../omp/types";
import { Icon, type IconName } from "../ui/icons";
import {
	approvalIcon,
	baseName,
	NoteDraftsContext,
	toolLabel,
	useToolApproval,
} from "./ToolApprovalCard";
import { InQueueContext, requestHeading, UiRequestCard } from "./UiRequestCard";
import { useDockRoom } from "./useDockRoom";

function levelOf(
	req: ExtensionUiRequest,
	approval: ToolApproval | null,
): ApprovalLevel | null {
	if (approval) return approval.level;
	const gate = req.method === "select" ? parseGateCard(req) : null;
	if (gate) return gateLevel(gate);
	const confirm = parseConfirmCard(req);
	return confirm ? confirmLevel(confirm) : null;
}

/** 列表里的一件：要做什么、是哪一类、轻重。 */
function describe(
	req: ExtensionUiRequest,
	a: ToolApproval | null,
	t: TFunction,
): { icon: IconName; what: string; kind: string } {
	if (a) {
		const [first] = a.paths;
		return {
			icon: approvalIcon(a),
			what:
				a.intent ??
				(a.source?.text.split("\n", 1)[0] ||
					(first && baseName(first)) ||
					toolLabel(a.tool)),
			kind: t(`ui.queue.kind.${a.kind}`),
		};
	}
	const gate = req.method === "select" ? parseGateCard(req) : null;
	if (gate)
		return {
			icon: "shield",
			what: gate.actionDescription ?? gate.target ?? t("ui.gate.head"),
			kind: t("ui.queue.kind.gate"),
		};
	const [question] =
		req.method === "ask" || req.method === "askDialog" ? req.questions : [];
	const confirm = req.method === "confirm";
	return {
		icon: confirm ? "shield" : "message",
		what: question?.question ?? requestHeading(req, t).head,
		kind: t(confirm ? "ui.queue.kind.confirm" : "ui.queue.kind.ask"),
	};
}

function QueueItem({
	threadId,
	req,
	current,
	onPick,
}: {
	threadId: string;
	req: ExtensionUiRequest;
	current: boolean;
	onPick: () => void;
}): ReactNode {
	const { t } = useTranslation();
	const approval = useToolApproval(threadId, req);
	const { icon, what, kind } = describe(req, approval, t);
	const level = levelOf(req, approval);
	return (
		<li>
			<button
				type="button"
				data-queue-item={req.id}
				aria-current={current}
				onClick={onPick}
				title={what}
				className={`flex w-full items-center gap-2.5 rounded-lg px-2.5 py-1.5 text-left transition-colors duration-150 focus-visible:outline-2 focus-visible:outline-accent focus-visible:-outline-offset-2 pointer-coarse:min-h-11 ${current ? "bg-active" : "hover:bg-hover active:bg-active"}`}
			>
				<Icon
					name={icon}
					size={14}
					aria-hidden
					className={`shrink-0 ${current ? "text-fg" : "text-faint"}`}
				/>
				<span className="min-w-0 flex-1">
					<span
						className={`block truncate text-sm ${current ? "font-medium text-fg" : "text-muted"}`}
					>
						{what}
					</span>
					<span className="block truncate text-2xs text-faint">
						{kind}
						{level === "high" && (
							<>
								{" · "}
								<span className="font-medium text-err">
									{t("ui.approval.high")}
								</span>
							</>
						)}
						{level === "unknown" && ` · ${t("ui.approval.unknown")}`}
					</span>
				</span>
			</button>
		</li>
	);
}

export function RequestQueue({
	threadId,
	reqs,
}: {
	threadId: string;
	reqs: readonly ExtensionUiRequest[];
}): ReactNode {
	const { t } = useTranslation();
	const root = useRef<HTMLDivElement>(null);
	useDockRoom(root);
	const [at, setAt] = useState({ id: "", index: 0 });
	const [listed, setListed] = useState(false);
	const [notes] = useState(() => new Map<string, string>());
	const found = reqs.findIndex((r) => r.id === at.id);
	// 选中的那件已经不在：看原来位置上的下一件
	const index = found >= 0 ? found : Math.min(at.index, reqs.length - 1);
	const req = reqs[index];
	const id = req?.id;
	/** 主人最近在哪一件上动过手 */
	const acted = useRef<string | undefined>(undefined);
	const shown = useRef(id);
	useLayoutEffect(() => {
		if (id !== undefined) setAt({ id, index });
	}, [id, index]);
	useLayoutEffect(() => {
		const was = shown.current;
		shown.current = id;
		// 在卡上点掉一件后焦点随按钮消失：落到列表里的下一件（没有列表时落到卡片上），从不落在批准按钮上
		if (was === id || acted.current !== was) return;
		if (document.activeElement !== document.body) return;
		const item = root.current?.querySelector<HTMLElement>(
			"[data-queue-item][aria-current=true]",
		);
		// 窄处列表收着，焦点进不去
		item?.focus({ preventScroll: true });
		if (document.activeElement === document.body)
			root.current?.focus({ preventScroll: true });
	}, [id]);
	if (!req) return null;
	const many = reqs.length > 1;
	const otherHigh = reqs.some(
		(r) => r.id !== id && levelOf(r, parseToolApproval(r)) === "high",
	);
	const pick = (next: number) => {
		const to = reqs[next];
		if (to) setAt({ id: to.id, index: next });
		setListed(false);
	};
	const keys = (e: KeyboardEvent<HTMLElement>) => {
		if (e.key !== "ArrowDown" && e.key !== "ArrowUp") return;
		const items = [
			...e.currentTarget.querySelectorAll<HTMLElement>("[data-queue-item]"),
		];
		const from = items.indexOf(document.activeElement as HTMLElement);
		if (from < 0) return;
		e.preventDefault();
		items[from + (e.key === "ArrowDown" ? 1 : -1)]?.focus();
	};
	return (
		<div
			ref={root}
			data-dock-card=""
			data-request-queue={reqs.length}
			tabIndex={-1}
			onClickCapture={() => {
				acted.current = id;
			}}
			className="@container flex max-h-dock-card flex-col overflow-hidden outline-none"
		>
			<div className="flex min-h-0 flex-1 flex-col @2xl:flex-row">
				{many && (
					<nav
						aria-label={t("ui.queue.title")}
						className="flex max-h-[45%] shrink-0 flex-col border-[var(--glass-line)] border-b @2xl:max-h-none @2xl:w-56 @2xl:border-r @2xl:border-b-0"
					>
						<button
							type="button"
							aria-expanded={listed}
							onClick={() => setListed((v) => !v)}
							className="flex min-h-9 shrink-0 items-center gap-2 px-4 text-left text-muted text-xs tabular-nums hover:bg-hover pointer-coarse:min-h-11 @2xl:hidden"
						>
							{t("ui.queue.at", { index: index + 1, count: reqs.length })}
							<span className="flex-1" />
							{otherHigh && (
								<span className="font-medium text-err">
									{t("ui.queue.otherHigh")}
								</span>
							)}
							<Icon
								name="chevronDown"
								size={12}
								aria-hidden
								className={`shrink-0 text-faint transition-transform duration-150 ${listed ? "rotate-180" : ""}`}
							/>
						</button>
						<p className="m-0 hidden shrink-0 items-baseline gap-2 px-4 pt-3 pb-1.5 text-faint text-xs tabular-nums @2xl:flex">
							<span className="font-medium text-muted">
								{t("ui.queue.title")}
							</span>
							{t("ui.queue.count", { count: reqs.length })}
						</p>
						<ul
							onKeyDown={keys}
							className={`m-0 min-h-0 list-none flex-col gap-0.5 overflow-y-auto overscroll-contain px-1.5 pb-1.5 @2xl:flex @2xl:max-h-64 ${listed ? "flex" : "hidden"}`}
						>
							{reqs.map((r, i) => (
								<QueueItem
									key={r.id}
									threadId={threadId}
									req={r}
									current={r.id === id}
									onPick={() => pick(i)}
								/>
							))}
						</ul>
					</nav>
				)}
				<NoteDraftsContext.Provider value={notes}>
					<InQueueContext.Provider value={true}>
						<UiRequestCard
							key={req.id}
							threadId={threadId}
							req={req}
							queued={0}
						/>
					</InQueueContext.Provider>
				</NoteDraftsContext.Provider>
			</div>
		</div>
	);
}
