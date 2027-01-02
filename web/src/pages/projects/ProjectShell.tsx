/**
 * 项目分区各页的外框（M24）：纸面、可拖动的页头（ChromeLead / 侧栏开关 / 面包屑 / 动作 / 窗口控件）与正文容器；
 * 已归档的项目在正文最前面放归档提示与「取消归档」。`ProjectGate` 按路由里的 projectId 取项目（含已归档），
 * 加载中、不存在与读取失败各有一屏。
 */
import { useQueryClient } from "@tanstack/react-query";
import { Fragment, type ReactNode, useRef } from "react";
import { useTranslation } from "react-i18next";
import { Link, useNavigate, useParams } from "react-router";
import { api, type Project, unwrap } from "../../api/client";
import { qk } from "../../api/queries";
import {
	PageHeader,
	PageTop,
	useNativePage,
} from "../../components/layout/PageHeader";
import {
	PAGE_LIST,
	PAGE_PAD,
	PAGE_WIDE,
} from "../../components/layout/page-width";
import { useAsync } from "../../components/settings/useAsync";
import {
	badgeSeg,
	type HeaderTool,
} from "../../components/thread/CompactHeader";
import { Callout, ProjectBadge, Sheet } from "../../components/ui/data";
import { Icon } from "../../components/ui/icons";
import {
	Button,
	ErrorText,
	type MenuItem,
} from "../../components/ui/primitives";
import { LoadError, Skeleton } from "../../components/ui/QueryState";
import { useNerdMask } from "../../lib/nerd-mask";
import { useKeyboardReveal } from "../../lib/use-keyboard-reveal";
import { useBreakpoint } from "../../lib/viewport";
import { useProject } from "./useProject";

/** 面包屑的一段；`to` 缺省时是纯文字（最后一段总是页面标题 h1）。 */
export interface Crumb {
	label: string;
	to?: string;
}

const H1 = "min-w-0 truncate font-semibold text-sm";
const CRUMB_LINK =
	"min-w-0 truncate text-muted text-sm transition-colors duration-150 hover:text-fg";

function Sep(): ReactNode {
	return (
		<span aria-hidden className="shrink-0 text-faint text-sm">
			/
		</span>
	);
}

/** 页头标题区：项目 / <项目> / 各段 crumb；没有项目也没有 crumb 时只有「项目」标题。 */
function Breadcrumb({
	project,
	crumbs,
}: {
	project?: Project;
	crumbs: readonly Crumb[];
}): ReactNode {
	const { t } = useTranslation();
	if (!project && crumbs.length === 0)
		return (
			<>
				<Icon name="folder" size={16} className="shrink-0 text-faint" />
				<h1 className={H1}>{t("projects.title")}</h1>
			</>
		);
	const last = crumbs.length - 1;
	return (
		<nav
			aria-label={t("projectShell.breadcrumb")}
			className="flex min-w-0 items-center gap-1.5"
		>
			{/* 窄屏省掉根节点，把位置留给项目名与页面标题 */}
			<span className="hidden shrink-0 items-center gap-1.5 sm:inline-flex">
				<Link to="/projects" className={CRUMB_LINK}>
					{t("projects.title")}
				</Link>
				<Sep />
			</span>
			{project &&
				(crumbs.length > 0 ? (
					<Link
						to={`/projects/${project.id}`}
						className={`flex min-w-0 items-center gap-1.5 ${CRUMB_LINK}`}
					>
						<ProjectBadge name={project.name} icon={project.icon} size={18} />
						<span className="truncate">{project.name}</span>
					</Link>
				) : (
					<>
						<ProjectBadge name={project.name} icon={project.icon} size={18} />
						<h1 className={H1}>{project.name}</h1>
					</>
				))}
			{crumbs.map((c, i) => (
				<Fragment key={c.label}>
					{(project || i > 0) && <Sep />}
					{i === last ? (
						<h1 className={H1}>{c.label}</h1>
					) : c.to ? (
						<Link to={c.to} className={CRUMB_LINK}>
							{c.label}
						</Link>
					) : (
						<span className="min-w-0 truncate text-muted text-sm">
							{c.label}
						</span>
					)}
				</Fragment>
			))}
		</nav>
	);
}

/** 归档提示：说明归档的效果，带「取消归档」。 */
function ArchivedNotice({ project }: { project: Project }): ReactNode {
	const { t } = useTranslation();
	const qc = useQueryClient();
	const unarchive = useAsync();
	return (
		<div data-testid="project-archived" className="flex flex-col gap-1">
			<Callout
				tone="neutral"
				icon="archive"
				role="status"
				title={t("projectShell.archivedTitle")}
				actions={
					<Button
						size="sm"
						pending={unarchive.busy}
						onClick={() =>
							void unarchive.run(async () => {
								await unwrap(
									api.PATCH("/api/v1/projects/{id}", {
										params: { path: { id: project.id } },
										body: { archived: false },
									}),
								);
								await qc.invalidateQueries({ queryKey: qk.projects });
							})
						}
					>
						{t("projectShell.unarchive")}
					</Button>
				}
			>
				{t(
					project.hosted
						? "projectShell.archivedBodyHosted"
						: "projectShell.archivedBody",
				)}
			</Callout>
			<ErrorText error={unarchive.error} />
		</div>
	);
}

export function ProjectShell({
	project,
	crumbs = [],
	actions,
	tools,
	menu = [],
	wide = false,
	fill = false,
	children,
}: {
	project?: Project;
	crumbs?: readonly Crumb[];
	actions?: ReactNode;
	/** iOS 悬浮页头里与 `actions` 对应的图标钮与标题菜单（见 `PageHeader`） */
	tools?: HeaderTool[];
	menu?: MenuItem[];
	wide?: boolean;
	/** 正文占满可视高度、不整页滚动：页面自己安排各栏的内部滚动（提交子页的左右分栏）；子元素用 flex-1 min-h-0 撑开 */
	fill?: boolean;
	children: ReactNode;
}): ReactNode {
	const { t } = useTranslation();
	const navigate = useNavigate();
	const bp = useBreakpoint();
	const scroller = useRef<HTMLDivElement>(null);
	useKeyboardReveal(scroller);
	const mask = useNerdMask(project?.icon, useNativePage());
	// 悬浮页头放不下面包屑：左钮回到上一级，各级都列在标题菜单里
	const parents = [
		{ label: t("projects.title"), to: "/projects" },
		...(project && crumbs.length > 0
			? [{ label: project.name, to: `/projects/${project.id}` }]
			: []),
		...crumbs
			.slice(0, -1)
			.flatMap(({ label, to }) => (to === undefined ? [] : [{ label, to }])),
	];
	const root = !project && crumbs.length === 0;
	const last = crumbs.at(-1)?.label;
	const up: MenuItem[] = parents.toReversed().map(({ label, to }, i) => ({
		key: `up-${i}`,
		icon: "folder",
		label,
		onSelect: () => navigate(to),
	}));
	return (
		<Sheet
			inset={bp === "expanded"}
			className="relative flex h-full min-h-0 flex-col"
		>
			<PageHeader
				icon="folder"
				title={last ?? project?.name ?? t("projects.title")}
				heading={<Breadcrumb project={project} crumbs={crumbs} />}
				actions={actions}
				flow={fill}
				nav={{
					id: `project:${project?.id ?? "all"}:${crumbs.length}`,
					...(project && {
						glyph: (
							<ProjectBadge name={project.name} icon={project.icon} size={16} />
						),
						nativeIcon: (dark) => badgeSeg(project, mask, dark).icon,
					}),
					back: root ? undefined : parents.at(-1)?.to,
					meta: project && last ? [{ text: project.name }] : [],
					tools,
					menu: root && menu.length > 0 ? [menu] : [menu, up],
				}}
			/>
			<div
				ref={scroller}
				className={`min-h-0 flex-1 ${PAGE_PAD} pb-page! ${fill ? "overflow-hidden" : "overflow-y-auto"}`}
			>
				{!fill && <PageTop />}
				<div
					className={`${wide ? PAGE_WIDE : PAGE_LIST} flex flex-col gap-3 ${fill ? "h-full" : ""}`}
				>
					{project?.archivedAt ? <ArchivedNotice project={project} /> : null}
					{children}
				</div>
			</div>
		</Sheet>
	);
}

/** 按路由里的 projectId 取项目后渲染 children；加载中、不存在或读取失败时给出对应的一屏。 */
export function ProjectGate({
	children,
}: {
	children: (p: Project) => ReactNode;
}): ReactNode {
	const { t } = useTranslation();
	const { projectId } = useParams();
	const found = useProject(projectId);
	if (found.status === "loading")
		return (
			<ProjectShell>
				<Skeleton variant="block" height={96} />
				<Skeleton count={4} />
			</ProjectShell>
		);
	if (found.status === "failed")
		return (
			<ProjectShell>
				<LoadError query={found.query} />
			</ProjectShell>
		);
	if (found.status === "missing")
		return (
			<ProjectShell>
				<div
					data-testid="project-not-found"
					className="flex flex-col items-center gap-2 p-8 text-center"
				>
					<p className="text-muted text-sm">{t("projectsPage.notFound")}</p>
					<Link to="/projects" className="text-accent-ink text-sm underline">
						{t("projects.title")}
					</Link>
				</div>
			</ProjectShell>
		);
	return <Fragment key={found.project.id}>{children(found.project)}</Fragment>;
}
