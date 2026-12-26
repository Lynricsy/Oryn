/**
 * 项目的线程子页（M24）：本项目全部线程（含已归档），按标题与标签搜索、按状态筛选；搜索词与状态写进 URL
 * （`?q=`、`?status=`），分区记住的地址带着它们，刷新与切分区回来都保持。
 */
import { type ReactNode, useEffect, useRef, useState } from "react";
import { useTranslation } from "react-i18next";
import { useSearchParams } from "react-router";
import type { Project } from "../../api/client";
import { useNow } from "../../components/layout/pane-parts";
import { Card } from "../../components/ui/data";
import { Icon } from "../../components/ui/icons";
import {
	Button,
	EmptyState,
	TextInput,
	tabClass,
} from "../../components/ui/primitives";
import { LoadError, Skeleton } from "../../components/ui/QueryState";
import { useDebounced } from "../../lib/use-debounced";
import { NewThreadButton, useNewThreadTool } from "./home/HeaderActions";
import { ProjectThreadRow } from "./home/ProjectThreadRow";
import { ProjectGate, ProjectShell } from "./ProjectShell";
import {
	matchesQuery,
	STATUS_FILTERS,
	type ThreadStatusFilter,
	useProjectThreads,
} from "./project-threads";

const STATUSES: readonly ThreadStatusFilter[] = [
	"all",
	"active",
	"archived",
	"shipped",
];

export function ProjectThreadsPage(): ReactNode {
	return <ProjectGate>{(p) => <ProjectThreads project={p} />}</ProjectGate>;
}

function ProjectThreads({ project }: { project: Project }): ReactNode {
	const { t } = useTranslation();
	const [sp, setSp] = useSearchParams();
	// 非法值按「全部」处理
	const status = STATUSES.find((s) => s === sp.get("status")) ?? "all";
	const urlQ = sp.get("q") ?? "";
	const [text, setText] = useState(urlQ);
	const debounced = useDebounced(text, 200);
	// 最近一次写进 URL 的搜索词：URL 变成别的值才是外部改动（清除筛选、浏览器后退），这时同步回输入框
	const written = useRef(urlQ);
	const setSpRef = useRef(setSp);
	setSpRef.current = setSp;
	useEffect(() => {
		if (urlQ === written.current) return;
		written.current = urlQ;
		setText(urlQ);
	}, [urlQ]);
	useEffect(() => {
		const next = debounced.trim() ? debounced : "";
		if (next === written.current) return;
		written.current = next;
		setSpRef.current(
			(prev) => {
				const n = new URLSearchParams(prev);
				if (next) n.set("q", next);
				else n.delete("q");
				return n;
			},
			{ replace: true },
		);
	}, [debounced]);
	const pickStatus = (s: ThreadStatusFilter) =>
		setSp(
			(prev) => {
				const n = new URLSearchParams(prev);
				if (s === "all") n.delete("status");
				else n.set("status", s);
				return n;
			},
			{ replace: true },
		);

	const now = useNow();
	const { threads, archivedQueries } = useProjectThreads(project.id);
	const shown = threads
		.filter(STATUS_FILTERS[status])
		.filter((th) => matchesQuery(th, urlQ));
	const newThread = useNewThreadTool(project);
	// 归档的还没读到（或没读成）时不说「没有」；「活跃」只看实时索引，有线程就能断定筛不筛得到
	const unknown =
		archivedQueries.some((q) => q.data === undefined) &&
		(status !== "active" || threads.length === 0);
	const loadingArchived =
		unknown && archivedQueries.some((q) => q.data === undefined && !q.error);

	return (
		<ProjectShell
			project={project}
			wide
			crumbs={[{ label: t("projectThreads.title") }]}
			actions={<NewThreadButton project={project} />}
			tools={newThread}
		>
			<div data-testid="project-threads" className="flex flex-col gap-3">
				<div className="flex flex-wrap items-center gap-2">
					<div className="relative min-w-0 flex-1 basis-48">
						<Icon
							name="search"
							size={14}
							className="pointer-events-none absolute top-1/2 left-2.5 -translate-y-1/2 text-faint"
						/>
						<TextInput
							type="search"
							className="pl-8"
							aria-label={t("projectThreads.search")}
							placeholder={t("projectThreads.search")}
							value={text}
							onChange={(e) => setText(e.target.value)}
						/>
					</div>
					{/* biome-ignore lint/a11y/useSemanticElements: 分段按钮（aria-pressed），不是表单字段集 */}
					<div
						role="group"
						aria-label={t("projectThreads.statusLabel")}
						className="flex shrink-0 items-center gap-0.5 rounded-full bg-inset p-0.5"
					>
						{STATUSES.map((s) => (
							<button
								key={s}
								type="button"
								aria-pressed={status === s}
								onClick={() => pickStatus(s)}
								className={`${tabClass(status === s)} h-6 ${status === s ? "bg-panel shadow-xs" : ""}`}
							>
								{t(`projectThreads.status.${s}`)}
							</button>
						))}
					</div>
				</div>
				{archivedQueries.map((q, i) => (
					// biome-ignore lint/suspicious/noArrayIndexKey: 固定的两个查询，顺序不变
					<LoadError key={i} query={q} />
				))}
				{shown.length > 0 ? (
					<Card>
						<ul className="-mx-2 p-2">
							{shown.map((th) => (
								<ProjectThreadRow
									key={th.id}
									thread={th}
									projectId={project.id}
									now={now}
								/>
							))}
						</ul>
					</Card>
				) : unknown ? null : threads.length === 0 ? (
					<EmptyState icon="chats" title={t("projectHome.noThreads")} />
				) : (
					<EmptyState icon="search" title={t("projectThreads.noMatch")}>
						<Button
							size="sm"
							onClick={() => setSp(new URLSearchParams(), { replace: true })}
						>
							{t("projectThreads.clear")}
						</Button>
					</EmptyState>
				)}
				{loadingArchived && <Skeleton count={shown.length > 0 ? 1 : 4} />}
			</div>
		</ProjectShell>
	);
}
