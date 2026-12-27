/** 分析页各块共用的外框与合入行。 */
import {
	type KeyboardEvent,
	type ReactNode,
	type RefObject,
	useLayoutEffect,
	useRef,
	useState,
} from "react";
import { useTranslation } from "react-i18next";
import { Link } from "react-router";
import { useNow } from "../../../../components/layout/pane-parts";
import { Icon } from "../../../../components/ui/icons";
import { formatDateTime, formatRelative } from "../../../../lib/format";
import { CommitLead, useRoleFace } from "../CommitLead";
import { Delta } from "../CommitStat";
import { useAnalysis } from "./context";
import type { Merge } from "./model";
import { Tip, tipProps } from "./tip";

export const MORE =
	"inline-flex h-8 items-center self-start text-accent-ink text-xs font-medium hover:underline pointer-coarse:h-10";

export function Block({
	title,
	how,
	note,
	actions,
	testId,
	children,
}: {
	title: ReactNode;
	/** 怎么算的，悬停标题时出现 */
	how?: string;
	note?: ReactNode;
	actions?: ReactNode;
	testId: string;
	children: ReactNode;
}): ReactNode {
	return (
		<section
			data-testid={testId}
			className="flex min-w-0 flex-1 flex-col rounded-lg border border-border bg-panel px-3 pt-2.5 pb-3 sm:px-4 sm:pt-3"
		>
			<header className="mb-2 flex min-h-7 items-center gap-2">
				<h3
					className="min-w-0 truncate rounded-xs font-semibold text-sm"
					{...(how
						? {
								...tipProps(() => (
									<Tip title={title}>
										<p>{how}</p>
									</Tip>
								)),
								// 键盘也要能看到算法
								tabIndex: 0,
								"aria-description": how,
							}
						: {})}
				>
					{title}
				</h3>
				{note && <small className="shrink-0 text-faint text-xs">{note}</small>}
				<span className="flex-1" />
				{actions}
			</header>
			{children}
		</section>
	);
}

/** 元素的宽度；还没量到时为 0。 */
export function useWidth<E extends HTMLElement>(): [
	RefObject<E | null>,
	number,
] {
	const ref = useRef<E>(null);
	const [width, setWidth] = useState(0);
	useLayoutEffect(() => {
		const el = ref.current;
		if (!el) return;
		const read = () => setWidth(el.clientWidth);
		read();
		if (typeof ResizeObserver === "undefined") return;
		const ro = new ResizeObserver(read);
		ro.observe(el);
		return () => ro.disconnect();
	}, []);
	return [ref, width];
}

/** 一组点只占一个 Tab 位，方向键在其中移动。`n` 是个数，元素用 `data-stop={i}` 标出。 */
export function useStops(n: number): {
	stop: number;
	setStop: (i: number) => void;
	onKeyDown: (e: KeyboardEvent<Element>) => void;
} {
	const [at, setStop] = useState(n - 1);
	const stop = Math.max(0, Math.min(at, n - 1));
	return {
		stop,
		setStop,
		onKeyDown: (e) => {
			const step = { ArrowLeft: -1, ArrowUp: -1, ArrowRight: 1, ArrowDown: 1 }[
				e.key
			];
			if (!step) return;
			e.preventDefault();
			const next = Math.max(0, Math.min(n - 1, stop + step));
			setStop(next);
			e.currentTarget
				.querySelector<HTMLElement>(`[data-stop="${next}"]`)
				?.focus();
		},
	};
}

export function useWho(): (m: Merge) => string {
	const face = useRoleFace();
	return (m) =>
		m.commit.role ? face(m.commit.role).name : m.commit.authorName;
}

/** 一次合入：头像、标题、谁做的、编号与改动大小。 */
export function MergeRow({
	merge: m,
	add,
	del,
	thread = false,
}: {
	merge: Merge;
	add: number;
	del: number;
	/** 带上线程入口 */
	thread?: boolean;
}): ReactNode {
	const { t } = useTranslation();
	const { project, avatar } = useAnalysis();
	const who = useWho();
	const now = useNow();
	const pull = m.commit.pull ?? m.title.pull;
	return (
		<li
			data-testid="analysis-merge"
			className="relative -mx-2 flex min-h-11 items-center gap-3 rounded-md px-2 py-1 hover:bg-hover"
		>
			<CommitLead commit={m.commit} size={28} badge authorAvatar={avatar} />
			<div className="min-w-0 flex-1">
				<Link
					to={`/projects/${project.id}/commits/${m.commit.sha}`}
					title={m.title.title}
					className="block truncate font-medium text-sm after:absolute after:inset-0"
				>
					{m.title.title}
				</Link>
				<span className="flex min-w-0 items-baseline gap-1.5 text-muted text-xs">
					<span className="truncate">{who(m)}</span>
					{pull && <span className="shrink-0 text-faint">#{pull}</span>}
					<Delta additions={add} deletions={del} />
				</span>
			</div>
			<time
				title={formatDateTime(m.ts)}
				className="shrink-0 text-faint text-xs tabular-nums"
			>
				{formatRelative(m.ts, now)}
			</time>
			{thread && m.commit.thread && (
				<Link
					to={`/t/${m.commit.thread.id}`}
					title={m.commit.thread.title}
					aria-label={t("projectRepo.analysis.openThread", {
						title: m.commit.thread.title,
					})}
					className="relative inline-flex size-7 shrink-0 items-center justify-center rounded-md text-muted hover:bg-active hover:text-fg pointer-coarse:size-10"
				>
					<Icon name="message" size={14} aria-hidden />
				</Link>
			)}
		</li>
	);
}

/** 提示里的一次合入。 */
export function MergeLine({ merge: m }: { merge: Merge }): ReactNode {
	const { avatar } = useAnalysis();
	return (
		<p className="flex min-w-0 items-center gap-1.5">
			<CommitLead commit={m.commit} size={16} authorAvatar={avatar} />
			<span className="truncate">{m.title.title}</span>
		</p>
	);
}

export const baseName = (p: string): string => p.slice(p.lastIndexOf("/") + 1);
export const dirName = (p: string): string =>
	p.slice(0, Math.max(0, p.lastIndexOf("/")));
