/**
 * 首页项目胶囊的弹层：「无项目」、项目列表、关联仓库勾选（所选项目有可挂载的关联仓库时）同在一个滚动体里，
 * 底部「新建项目」固定。只固定这一行：视口很矮、弹层被压到最低（`Floating` 的 96px）时，滚动体仍至少露出一行，
 * 项目与关联仓库都滚得到，新建入口也不被裁掉。
 * 项目按最近一次提示排序（与项目总览同一比较器：agent 干活时不换位，没有线程的按创建时间），已归档的不列。
 * 只在打开时挂载，线程索引的订阅也只在这段时间里；打开时所选项目滚进视野。
 */
import {
	type ReactNode,
	type RefObject,
	useLayoutEffect,
	useMemo,
	useRef,
} from "react";
import { useTranslation } from "react-i18next";
import type { Project } from "../../api/client";
import type { ProjectLink } from "../../api/project-links-queries";
import { byPrompted, projectActivity } from "../../lib/project-activity";
import { useIndex } from "../../state/stores";
import { ProjectBadge } from "../ui/data";
import { Icon } from "../ui/icons";
import { Option, Popover, PopoverLabel } from "../ui/PickerPopover";
import { Checkbox } from "../ui/primitives";

/** 弹层高度上限（px）：约 10 行项目；实际还会被托盘上方的可用空间压低。 */
const MAX_HEIGHT = 420;

export function ProjectPickerPopover({
	anchor,
	projects,
	projectId,
	linkable,
	linkedChecked,
	onPick,
	onToggleLinked,
	onCreate,
	onClose,
}: {
	anchor?: RefObject<HTMLElement | null>;
	projects: readonly Project[];
	projectId: string | undefined;
	/** 所选项目可挂载的关联仓库；空数组 = 不显示这一段 */
	linkable: readonly ProjectLink[];
	linkedChecked: readonly string[];
	/** 选中项目；undefined = 无项目 */
	onPick: (projectId: string | undefined) => void;
	onToggleLinked: (linkedProjectId: string) => void;
	onCreate: () => void;
	onClose: () => void;
}): ReactNode {
	const { t } = useTranslation();
	const threads = useIndex((s) => s.threads);
	const sorted = useMemo(() => {
		const activity = projectActivity(Object.values(threads));
		return projects.filter((p) => !p.archivedAt).sort(byPrompted(activity));
	}, [projects, threads]);
	const scrollRef = useRef<HTMLDivElement>(null);
	const selectedRef = useRef<HTMLDivElement>(null);
	// 所选项目滚进视野。`Floating` 先按上限排版、首帧绘制前才按可用空间压低高度，所以跟着滚动区的尺寸走：
	// 每次定高后不在视野里就挪 scrollTop（只滚本列表，不带动外层）；用户动过列表就不再跟。
	useLayoutEffect(() => {
		const box = scrollRef.current;
		const row = selectedRef.current;
		if (!box || !row) return;
		const reveal = () => {
			const b = box.getBoundingClientRect();
			const r = row.getBoundingClientRect();
			if (r.top < b.top) box.scrollTop += r.top - b.top;
			else if (r.bottom > b.bottom) box.scrollTop += r.bottom - b.bottom;
		};
		reveal();
		if (typeof ResizeObserver === "undefined") return;
		const ro = new ResizeObserver(reveal);
		ro.observe(box);
		const stop = () => ro.disconnect();
		const events = ["wheel", "touchstart", "pointerdown", "keydown"] as const;
		for (const ev of events)
			box.addEventListener(ev, stop, { once: true, passive: true });
		return () => {
			ro.disconnect();
			for (const ev of events) box.removeEventListener(ev, stop);
		};
	}, []);
	return (
		<Popover
			anchor={anchor}
			onClose={onClose}
			bare
			maxHeight={MAX_HEIGHT}
			className="w-80 overflow-hidden"
		>
			<div
				ref={scrollRef}
				data-testid="home-project-scroll"
				className="min-h-0 flex-1 overflow-y-auto overscroll-contain p-1"
			>
				<Option
					selected={!projectId}
					leading={<Icon name="folder" size={14} />}
					onClick={() => onPick(undefined)}
				>
					{t("newThread.noProject")}
				</Option>
				<div data-testid="home-project-list">
					{sorted.map((p) => (
						<div key={p.id} ref={projectId === p.id ? selectedRef : undefined}>
							<Option
								selected={projectId === p.id}
								leading={<ProjectBadge name={p.name} icon={p.icon} />}
								hint={
									p.hosted
										? t("hostedRepo.label")
										: p.repoUrl?.replace(/^https?:\/\//, "")
								}
								onClick={() => onPick(p.id)}
							>
								{p.name}
							</Option>
						</div>
					))}
				</div>
				{linkable.length > 0 && (
					<div
						data-testid="home-linked-pick"
						className="mt-1 border-border/70 border-t pt-1"
					>
						<PopoverLabel>{t("linkedRepos.pick")}</PopoverLabel>
						{linkable.map((l) => (
							// biome-ignore lint/a11y/noLabelWithoutControl: 控件为 Checkbox 组件（内含原生 input）
							<label
								key={l.linkedProjectId}
								title={t("linkedRepos.pickHint")}
								className="flex w-full cursor-pointer items-center gap-2 rounded-md px-2 py-1.5 text-sm transition-colors duration-150 hover:bg-hover"
							>
								<Checkbox
									checked={linkedChecked.includes(l.linkedProjectId)}
									onChange={() => onToggleLinked(l.linkedProjectId)}
								/>
								<span className="min-w-0 shrink truncate">
									{l.linkedProjectName}
								</span>
								<span className="ml-auto min-w-0 shrink-[2] truncate font-mono text-faint text-xs">
									{l.mountName}
								</span>
							</label>
						))}
					</div>
				)}
			</div>
			<div className="shrink-0 border-border/70 border-t p-1">
				<Option
					selected={false}
					leading={<Icon name="plus" size={14} />}
					onClick={onCreate}
				>
					{t("projects.new")}
				</Option>
			</div>
		</Popover>
	);
}
