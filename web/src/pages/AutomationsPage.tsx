/**
 * 自动化 `/automations`：全部定时一条一张卡，要处理的在前；顶上是接下来 24 小时。
 * - 筛选在地址里：`?view=new|same|system`；`?project=<id>`（`none` = 没有项目）只看某个项目每次新建线程的定时。
 * - `?schedule=<id>` 直接打开那一条（侧栏的「全部运行」、失败通知、确认卡上的链接）。
 * - 「系统」是后台作业与操作记录（`SystemTab`）。旧地址 `/settings/automations` 会跳过来，参数照带。
 */
import { useQueries } from "@tanstack/react-query";
import {
	type ReactNode,
	useCallback,
	useEffect,
	useMemo,
	useRef,
	useState,
} from "react";
import { useTranslation } from "react-i18next";
import { useLocation, useSearchParams } from "react-router";
import { useSystemJobs } from "../api/automation-queries";
import { useProjects } from "../api/queries";
import {
	type Schedule,
	scheduleRunsQuery,
	useSchedule,
	useSchedules,
} from "../api/schedule-queries";
import {
	DayTimeline,
	type Upcoming,
} from "../components/automations/DayTimeline";
import { ScheduleCard } from "../components/automations/ScheduleCard";
import { SystemTab } from "../components/automations/SystemTab";
import {
	PageHeader,
	PageTop,
	usePageTopInset,
} from "../components/layout/PageHeader";
import { PAGE_PAD, PAGE_WIDE } from "../components/layout/page-width";
import { ScheduleDialog } from "../components/schedule/ScheduleDialog";
import { editTarget, scheduleTitle } from "../components/schedule/ScheduleRow";
import { nameHue, Sheet } from "../components/ui/data";
import {
	Button,
	EmptyState,
	IconButton,
	TextInput,
} from "../components/ui/primitives";
import { LoadError, Skeleton } from "../components/ui/QueryState";
import { Segmented } from "../components/ui/Segmented";
import {
	currentRun,
	hidesOpenRun,
	needsOwner,
	type ScheduleState,
	scheduleState,
} from "../lib/schedule-state";
import { useBreakpoint } from "../lib/viewport";
import { useIndex } from "../state/stores";
import { useRowAnchor } from "./settings/useRowAnchor";

const VIEWS = ["all", "new", "same", "system"] as const;
type View = (typeof VIEWS)[number];

/** 多到要找的时候才给搜索框。 */
const SEARCH_FROM = 9;

const CARD_GRID =
	"grid grid-cols-[repeat(auto-fill,minmax(min(300px,100%),1fr))] gap-3";

type Editing =
	| { kind: "new" }
	| { kind: "edit"; schedule: Schedule; runs: boolean }
	| { kind: "byId"; id: string };

/** `?schedule=<id>`：先取到定义再按模式打开对话框。 */
function DialogById({ id, onClose }: { id: string; onClose: () => void }) {
	const one = useSchedule(id);
	if (one.isPending) return null;
	if (!one.data) return <LoadError query={one} />;
	return (
		<ScheduleDialog
			scheduleId={id}
			target={editTarget(one.data)}
			onClose={onClose}
		/>
	);
}

/** 正在跑的在前，然后按下次时间；没有下次的靠后，停着的最后。 */
function order(s: Schedule, state: ScheduleState): number {
	if (state === "running" || state === "queued") return 0;
	if (!s.enabled) return Number.MAX_SAFE_INTEGER;
	return s.nextRunAt ?? Number.MAX_SAFE_INTEGER - 1;
}

function Cards({
	testId,
	title,
	list,
	onOpen,
}: {
	testId: string;
	title: string;
	list: readonly Schedule[];
	onOpen: (s: Schedule, runs?: boolean) => void;
}): ReactNode {
	if (list.length === 0) return null;
	return (
		<section data-testid={testId}>
			<h2 className="mb-2 px-0.5 font-semibold text-sm">
				{title}
				<span className="ml-2 font-normal text-muted tabular-nums">
					{list.length}
				</span>
			</h2>
			<div className={`${CARD_GRID} auto-rows-fr`}>
				{list.map((s) => (
					<ScheduleCard key={s.id} schedule={s} onOpen={onOpen} />
				))}
			</div>
		</section>
	);
}

export function AutomationsPage(): ReactNode {
	const { t } = useTranslation();
	const bp = useBreakpoint();
	const { hash } = useLocation();
	const [params, setParams] = useSearchParams();
	const all = useSchedules({});
	const jobs = useSystemJobs();
	const projects = useProjects();
	const threads = useIndex((st) => st.threads);
	const [editing, setEditing] = useState<Editing | null>(null);
	const [query, setQuery] = useState("");
	const bodyRef = useRef<HTMLDivElement>(null);
	useRowAnchor(bodyRef);
	const topInset = usePageTopInset();

	const patch = useCallback(
		(changes: Record<string, string | null>, replace = false) =>
			setParams(
				(prev) => {
					const next = new URLSearchParams(prev);
					for (const [k, v] of Object.entries(changes))
						if (v === null) next.delete(k);
						else next.set(k, v);
					return next;
				},
				{ replace },
			),
		[setParams],
	);
	const deepLink = params.get("schedule");
	// 打开即从地址里去掉：对话框拦后退时在历史里压着标记，关闭时再改地址会让后退重新打开它
	useEffect(() => {
		if (!deepLink) return;
		setEditing({ kind: "byId", id: deepLink });
		patch({ schedule: null }, true);
	}, [deepLink, patch]);

	const project = params.get("project");
	const asked = params.get("view");
	// 设置搜索与旧链接带着「系统」里某一组的锚点进来
	const view: View =
		asked === null && (hash === "#system-jobs" || hash === "#action-log")
			? "system"
			: (VIEWS.find((v) => v === asked) ?? "all");

	const schedules = all.data?.schedules;
	const scoped = useMemo(
		() =>
			(schedules ?? []).filter(
				(s) =>
					project === null ||
					(s.mode === "new_thread" &&
						(project === "none" ? !s.projectId : s.projectId === project)),
			),
		[schedules, project],
	);
	// 没结束的那次被后一次「跳过」盖住时，列表里看不出它在跑还是在等人，要读运行记录
	const hidden = useMemo(
		() => (schedules ?? []).filter(hidesOpenRun),
		[schedules],
	);
	const openRuns = useQueries({
		queries: hidden.map((s) => scheduleRunsQuery(s.id)),
	});
	const stateOf = (s: Schedule) => {
		const i = hidden.indexOf(s);
		return scheduleState(
			s,
			i < 0 ? s.lastRun : currentRun(s, openRuns[i]?.data?.runs),
		);
	};
	const nameOf = useCallback(
		(id: string | undefined) =>
			projects.data?.projects?.find((p) => p.id === id)?.name,
		[projects.data],
	);
	const titled = useMemo(
		() =>
			scoped.map((s) => ({
				schedule: s,
				title: scheduleTitle(
					s,
					s.threadId ? threads[s.threadId]?.title : undefined,
					t,
				),
				project: nameOf(
					s.projectId ??
						(s.threadId ? threads[s.threadId]?.projectId : undefined),
				),
			})),
		[scoped, threads, nameOf, t],
	);
	const counts: Record<View, number | undefined> = {
		all: schedules && scoped.length,
		new: schedules && scoped.filter((s) => s.mode === "new_thread").length,
		same: schedules && scoped.filter((s) => s.mode === "thread").length,
		system: jobs.data?.jobs.length,
	};
	const searchable = view !== "system" && scoped.length >= SEARCH_FROM;
	const words = searchable
		? query.toLocaleLowerCase().split(/\s+/).filter(Boolean)
		: [];
	const found = titled.filter(({ schedule: s, title, project: name }) => {
		if (view === "new" && s.mode !== "new_thread") return false;
		if (view === "same" && s.mode !== "thread") return false;
		const text = `${title} ${name ?? ""} ${s.prompt}`.toLocaleLowerCase();
		return words.every((w) => text.includes(w));
	});
	const list = found.map((x) => x.schedule);
	const upcoming: Upcoming[] = titled.map((x) => ({
		schedule: x.schedule,
		title: x.title,
		hue: nameHue(x.project ?? x.title),
	}));
	const urgent = list
		.filter((s) => needsOwner(stateOf(s)))
		.sort((a, b) => (b.lastRunAt ?? 0) - (a.lastRunAt ?? 0));
	const fine = list
		.filter((s) => !needsOwner(stateOf(s)))
		.sort((a, b) => order(a, stateOf(a)) - order(b, stateOf(b)));

	const open = useCallback(
		(schedule: Schedule, runs = false) =>
			setEditing({ kind: "edit", schedule, runs }),
		[],
	);
	const create = () => setEditing({ kind: "new" });
	const close = () => setEditing(null);
	const newItem = {
		key: "new",
		icon: "plus" as const,
		label: t("agentPages.new"),
		onSelect: create,
	};

	return (
		<Sheet
			inset={bp === "expanded"}
			className="relative flex h-full min-h-0 flex-col"
		>
			<PageHeader
				icon="clock"
				title={t("nav.automations")}
				actions={
					<Button variant="primary" size="sm" icon="plus" onClick={create}>
						{t("agentPages.new")}
					</Button>
				}
				nav={{
					id: "page:automations",
					tools: [{ id: "new", ...newItem }],
					menu: [[newItem]],
				}}
			/>
			<div
				data-testid="automations-scroll"
				style={{ scrollPaddingTop: topInset || undefined }}
				// 开关开着时用主题色，同设置页
				className={`min-h-0 flex-1 overflow-y-auto [--switch-on-fg:var(--brand-fg)] [--switch-on:var(--brand)] ${PAGE_PAD}`}
			>
				<PageTop />
				<div ref={bodyRef} className={`${PAGE_WIDE} flex flex-col gap-5`}>
					{view !== "system" && <DayTimeline items={upcoming} onOpen={open} />}
					<div className="-my-2 flex flex-wrap items-center gap-2">
						<Segmented
							label={t("automation.filter.label")}
							attr="data-view"
							options={VIEWS}
							value={view}
							onChange={(v) => patch({ view: v === "all" ? null : v })}
							text={(v) => (
								<>
									{t(`automation.filter.${v}`)}
									{counts[v] !== undefined && (
										<span className="ml-1.5 text-muted tabular-nums">
											{counts[v]}
										</span>
									)}
								</>
							)}
						/>
						{project !== null && (
							<span className="inline-flex h-7 items-center gap-1 rounded-full bg-inset pr-1 pl-3 text-xs">
								{t("automation.onlyProject", {
									name:
										project === "none"
											? t("sidebar.noProject")
											: (nameOf(project) ?? project),
								})}
								<IconButton
									icon="close"
									box="xs"
									label={t("automation.clearProject")}
									onClick={() => patch({ project: null })}
								/>
							</span>
						)}
						{searchable && (
							<div className="w-full sm:ml-auto sm:w-48">
								<TextInput
									type="search"
									value={query}
									aria-label={t("automation.search")}
									placeholder={t("automation.search")}
									onChange={(e) => setQuery(e.target.value)}
								/>
							</div>
						)}
					</div>
					{view === "system" ? (
						<SystemTab />
					) : (
						<>
							<LoadError query={all} />
							{all.isPending ? (
								<div className={CARD_GRID}>
									{["a", "b", "c"].map((k) => (
										<Skeleton key={k} variant="block" height={172} />
									))}
								</div>
							) : list.length > 0 ? (
								<>
									<Cards
										testId="automation-urgent"
										title={t("automation.needsYou")}
										list={urgent}
										onOpen={open}
									/>
									<Cards
										testId="automation-fine"
										title={t("automation.fine")}
										list={fine}
										onOpen={open}
									/>
								</>
							) : (
								all.data && (
									<EmptyState
										icon="clock"
										title={
											words.length > 0
												? t("automation.noMatch", { q: query.trim() })
												: t("automation.empty")
										}
									>
										{words.length > 0 ? (
											<Button size="sm" onClick={() => setQuery("")}>
												{t("common.clear")}
											</Button>
										) : (
											// 「同一线程」的要到那个线程里建，这里新建的不会出现在这一类
											view !== "same" && (
												<Button size="sm" icon="plus" onClick={create}>
													{t("agentPages.new")}
												</Button>
											)
										)}
									</EmptyState>
								)
							)}
						</>
					)}
				</div>
			</div>
			{editing?.kind === "new" && (
				<ScheduleDialog
					target={{
						mode: "new_thread",
						projectId: project && project !== "none" ? project : null,
					}}
					onClose={close}
				/>
			)}
			{editing?.kind === "edit" && (
				<ScheduleDialog
					scheduleId={editing.schedule.id}
					target={editTarget(editing.schedule)}
					atRuns={editing.runs}
					onClose={close}
				/>
			)}
			{editing?.kind === "byId" && (
				<DialogById key={editing.id} id={editing.id} onClose={close} />
			)}
		</Sheet>
	);
}
