/**
 * 仓库文件页（M24 阶段 ②，`/projects/<id>/files/<路径>?ref=`）：路径取 URL 的剩余部分，ref 缺省 = 基线。
 * 看目录时只有一份占满宽度的条目列表（表头是最近一次提交，下面接着这个目录的 README）；打开文件后左侧滑出文件树、
 * 右边是内容，树可以收起。页面占满可视高度、两栏各自滚动；窄屏没有树，整页滚动。从文件返回目录时回到原来的滚动位置。
 * `?view=history` 看这个文件的提交。右上角「找文件」在整个仓库里按名字找。
 * 不用 `FileBrowser`：它的选中项存在 localStorage、不进 URL，做不了深链接。
 * Git LFS 文件：能预览时在预览上方写明真实大小；取对象失败或超过预览上限时换成 `LfsFileState`（重试 / 只能下载）。
 */
import { useQueryClient } from "@tanstack/react-query";
import {
	type CSSProperties,
	Fragment,
	type ReactNode,
	useDeferredValue,
	useLayoutEffect,
	useMemo,
	useRef,
	useState,
} from "react";
import { useTranslation } from "react-i18next";
import { Link, useNavigate, useParams, useSearchParams } from "react-router";
import { ApiError, type Project } from "../../../api/client";
import {
	LFS_PREVIEW_MAX_BYTES,
	repoTreeQuery,
	useRepoCommits,
	useRepoTree,
} from "../../../api/repo-queries";
import { FileViewer } from "../../../components/files/FileViewer";
import { useWidthAtLeast } from "../../../components/files/hooks";
import { useNow } from "../../../components/layout/pane-parts";
import { Badge, Card } from "../../../components/ui/data";
import { Icon } from "../../../components/ui/icons";
import { EmptyState, IconButton } from "../../../components/ui/primitives";
import { LoadError, Skeleton } from "../../../components/ui/QueryState";
import { downloadUrl } from "../../../lib/artifacts/download";
import {
	baseName,
	parentPath,
	projectRepoSource,
} from "../../../lib/file-source";
import { formatBytes, formatCount } from "../../../lib/format";
import { isImeKeyEvent } from "../../../lib/ime";
import { useBreakpoint } from "../../../lib/viewport";
import { HeadCommit, HistoryLink } from "../home/HeadCommit";
import { CopyIconButton } from "../home/HeaderActions";
import { ReadmeCard } from "../home/ReadmeCard";
import { RepoBox } from "../home/RepoBox";
import { RepoEntryList } from "../home/RepoEntryList";
import { ProjectGate, ProjectShell } from "../ProjectShell";
import { CommitList } from "./CommitsPage";
import { FileHits, useFileHits } from "./FileHits";
import { LfsFileState } from "./LfsFileState";
import { repoFileHref, repoRelativeUrls } from "./paths";
import { RefPicker } from "./RefPicker";
import { RepoFileTree } from "./RepoFileTree";
import { RepoGate } from "./RepoGate";
import { RepoNav } from "./RepoNav";

/** 正文至少这么宽才放得下文件树 */
const TREE_MIN_WIDTH = 720;

/** 文件树是否收起：这次打开期间记住 */
let treeClosed = false;
/** 每个目录滚到了哪里，返回时放回原处；键是项目、ref 与路径 */
const spots = new Map<string, number>();

export function FilesPage(): ReactNode {
	return <ProjectGate>{(p) => <Files project={p} />}</ProjectGate>;
}

/** 文件页的地址；根目录不带结尾的 `/`。 */
function filesHref(projectId: string, path: string, ref: string): string {
	return path
		? repoFileHref(projectId, path, ref)
		: `/projects/${projectId}/files?ref=${encodeURIComponent(ref)}`;
}

/** 目录或文件的路径导航（根目录不显示，页头已经写了项目名）。 */
function PathNav({
	project,
	path,
	refName,
}: {
	project: Project;
	path: string;
	refName: string;
}): ReactNode {
	const { t } = useTranslation();
	const segs = path.split("/");
	const link = "min-w-0 truncate hover:text-fg hover:underline";
	return (
		<nav
			aria-label={t("projectRepo.files.path")}
			data-testid="repo-path"
			className="flex min-w-0 flex-wrap items-center gap-x-1 text-muted text-sm"
		>
			<Link to={filesHref(project.id, "", refName)} className={link}>
				{project.name}
			</Link>
			{segs.map((s, i) => {
				const to = segs.slice(0, i + 1).join("/");
				const last = i === segs.length - 1;
				return (
					<Fragment key={to}>
						<span aria-hidden className="text-faint">
							/
						</span>
						<Link
							to={filesHref(project.id, to, refName)}
							aria-current={last ? "page" : undefined}
							className={`${link} ${last ? "font-medium text-fg" : ""}`}
						>
							{s}
						</Link>
					</Fragment>
				);
			})}
			<CopyIconButton
				icon="copy"
				label={t("projectRepo.files.copyPath")}
				text={path}
				failText={t("projectRepo.copyFailed")}
			/>
		</nav>
	);
}

/** 目录滚到哪里就记到哪里，再次进入时放回去；文件总是从头看。`ready` 前内容还不够高，先不动。 */
function useScrollSpot(key: string, dir: boolean, ready: boolean) {
	const ref = useRef<HTMLDivElement>(null);
	useLayoutEffect(() => {
		const el = ref.current?.closest<HTMLElement>(".overflow-y-auto");
		if (!el || !ready) return;
		el.scrollTop = dir ? (spots.get(key) ?? 0) : 0;
		if (!dir) return;
		const save = () => spots.set(key, el.scrollTop);
		el.addEventListener("scroll", save, { passive: true });
		return () => el.removeEventListener("scroll", save);
	}, [key, dir, ready]);
	return ref;
}

function FilesBody({
	project,
	path,
	refName,
	split,
}: {
	project: Project;
	path: string;
	refName: string;
	split: boolean;
}): ReactNode {
	const { t } = useTranslation();
	const navigate = useNavigate();
	const qc = useQueryClient();
	const now = useNow();
	const [sp, setSp] = useSearchParams();
	const root = useRef<HTMLDivElement>(null);
	const wide = useWidthAtLeast(root, TREE_MIN_WIDTH, window.innerWidth);
	const [closed, setClosed] = useState(treeClosed);
	const [find, setFind] = useState("");
	// 上一个路径：返回目录时标出刚看过的那一项；换路径时清掉找文件的输入
	const [visit, setVisit] = useState({ path, from: "" });
	if (visit.path !== path) {
		setVisit({ path, from: visit.path });
		setFind("");
	}
	const tree = useRepoTree(project.id, refName, path, true);
	const commits = useRepoCommits(project.id, { ref: refName, path });
	const found = useFileHits(project.id, refName, useDeferredValue(find));
	const finding = find.trim() !== "";
	const source = useMemo(
		() => projectRepoSource(project.id, refName),
		[project.id, refName],
	);
	// Markdown 预览里的相对链接与图片相对文件所在目录
	const relativeTo = useMemo(
		() => repoRelativeUrls(project.id, refName, parentPath(path)),
		[project.id, refName, path],
	);
	const self = tree.data?.self;
	// 还没读到时先看上级目录（列表页或树里读过的）怎么说，点开文件的同时树就能滑出来
	const type =
		self?.type ??
		[true, false]
			.map((last) =>
				qc
					.getQueryData(
						repoTreeQuery(project.id, refName, parentPath(path), last).queryKey,
					)
					?.entries.find((e) => e.path === path),
			)
			.find((e) => e !== undefined)?.type;
	const isFile = path !== "" && (type === "file" || type === "symlink");
	const treeFits = split && wide && isFile && !finding;
	const treeOpen = treeFits && !closed;
	// 树第一次用到时才读；收起或回到目录后留着，滑回来时还是原样
	const [treePath, setTreePath] = useState("");
	if (treeOpen && treePath !== path) setTreePath(path);
	const spot = useScrollSpot(
		`${project.id}\0${refName}\0${path}`,
		!isFile,
		!!tree.data && !finding,
	);

	const search = `?${new URLSearchParams({ ref: refName, ...(path ? { path } : {}) })}`;
	const history = isFile && sp.get("view") === "history";
	const showHistory = (on: boolean) =>
		setSp(
			(p) => {
				if (on) p.set("view", "history");
				else p.delete("view");
				return p;
			},
			{ replace: true },
		);
	const total = commits.data?.pages[0]?.total;
	const last = commits.data?.pages[0]?.commits[0];
	const strip = last && (
		<HeadCommit
			projectId={project.id}
			commit={last}
			search={search}
			now={now}
			history={
				isFile ? (
					total !== undefined && (
						<button
							type="button"
							aria-pressed={history}
							onClick={() => showHistory(!history)}
							className="inline-flex shrink-0 items-center gap-1 rounded-md px-1.5 py-1 font-medium text-fg text-xs transition-colors duration-150 hover:bg-hover aria-pressed:bg-active"
						>
							<Icon
								name="history"
								size={14}
								aria-hidden
								className="text-faint"
							/>
							{t("projectRepo.files.changeCount", {
								count: total,
								n: formatCount(total),
							})}
						</button>
					)
				) : (
					<HistoryLink
						to={`/projects/${project.id}/commits${search}`}
						total={total}
					/>
				)
			}
		/>
	);
	const historyList = history && (
		<CommitList
			projectId={project.id}
			refName={refName}
			path={path}
			href={(sha) => `/projects/${project.id}/commits/${sha}${search}`}
			bare
		/>
	);

	let body: ReactNode;
	if (!tree.data) {
		const missing =
			tree.error instanceof ApiError && tree.error.code === "path_not_found";
		body = missing ? (
			<Card>
				<EmptyState icon="file" title={t("projectRepo.files.missing")}>
					<Link
						to={filesHref(project.id, "", refName)}
						className="text-accent-ink hover:underline"
					>
						{t("projectRepo.files.toRoot")}
					</Link>
				</EmptyState>
			</Card>
		) : tree.isPending ? (
			<Skeleton count={8} />
		) : (
			<LoadError query={tree} />
		);
	} else if (tree.data.self.type === "dir")
		body = (
			<>
				<LoadError query={tree} />
				<RepoBox header={strip}>
					<RepoEntryList
						projectId={project.id}
						refName={refName}
						tree={tree.data}
						from={visit.from}
					/>
				</RepoBox>
				<ReadmeCard projectId={project.id} refName={refName} dir={path} />
			</>
		);
	else if (tree.data.self.type === "submodule")
		body = (
			<Card>
				<EmptyState icon="box" title={tree.data.self.name}>
					<span className="font-mono text-xs">{tree.data.self.oid}</span>
				</EmptyState>
			</Card>
		);
	else {
		const file = tree.data.self;
		const lfsKind = file.lfs?.error
			? "error"
			: file.lfs && file.size > LFS_PREVIEW_MAX_BYTES
				? "large"
				: null;
		body = (
			<>
				<LoadError query={tree} />
				{file.lfs && !lfsKind && (
					<p
						data-testid="repo-lfs-note"
						className="flex items-center gap-2 text-faint text-xs"
					>
						<Badge title={t("projectRepo.lfs.badgeTitle")}>
							{t("projectRepo.lfs.badge")}
						</Badge>
						{t("projectRepo.lfs.stored", { size: formatBytes(file.size) })}
					</p>
				)}
				<RepoBox header={strip}>
					{lfsKind ? (
						historyList || (
							<LfsFileState
								kind={lfsKind}
								projectId={project.id}
								refName={refName}
								path={path}
								entry={file}
								onRetry={() => void tree.refetch()}
							/>
						)
					) : (
						<div data-testid="file-viewer">
							<FileViewer
								key={path}
								source={source}
								path={path}
								readOnly
								onDownload={(p) => {
									const url = source.downloadUrl(p);
									if (url) downloadUrl(url, baseName(p));
								}}
								relativeTo={relativeTo}
								fitContent
								extraTab={{
									label: t("projectRepo.files.history"),
									active: history,
									onSelect: showHistory,
									body: historyList,
								}}
							/>
						</div>
					)}
				</RepoBox>
			</>
		);
	}
	const content = (
		<div ref={spot} className="flex flex-col gap-3">
			{finding ? (
				<FileHits projectId={project.id} refName={refName} found={found} />
			) : (
				body
			)}
		</div>
	);
	return (
		<div
			ref={root}
			data-testid="repo-files"
			className={`flex flex-col gap-3 ${split ? "min-h-0 flex-1" : ""}`}
		>
			<div className="flex flex-wrap items-center gap-2">
				<RepoNav projectId={project.id} />
				<RefPicker
					projectId={project.id}
					value={refName}
					onChange={(ref) => navigate(filesHref(project.id, path, ref))}
				/>
				<label className="flex h-8 w-full items-center gap-2 rounded-md bg-inset px-2.5 text-sm focus-within:outline-2 focus-within:outline-[var(--ring)] sm:ml-auto sm:w-60">
					<Icon
						name="search"
						size={14}
						aria-hidden
						className="shrink-0 text-faint"
					/>
					<input
						type="search"
						data-testid="repo-find"
						aria-label={t("projectRepo.files.find")}
						placeholder={t("projectRepo.files.find")}
						spellCheck={false}
						autoCapitalize="off"
						autoCorrect="off"
						value={find}
						onChange={(e) => setFind(e.target.value)}
						onKeyDown={(e) => {
							if (isImeKeyEvent(e.nativeEvent)) return;
							if (e.key === "Escape") setFind("");
							const first = found.hits[0];
							if (e.key === "Enter" && first)
								navigate(repoFileHref(project.id, first.path, refName));
						}}
						className="min-w-0 flex-1 bg-transparent text-fg outline-none placeholder:text-faint"
					/>
				</label>
			</div>
			{path && !finding && (
				<div className="flex min-w-0 items-center gap-1.5">
					{treeFits && (
						<IconButton
							icon="sidebar"
							active={treeOpen}
							label={t(
								treeOpen
									? "projectRepo.files.hideTree"
									: "projectRepo.files.showTree",
							)}
							onClick={() => {
								treeClosed = !closed;
								setClosed(treeClosed);
							}}
						/>
					)}
					<PathNav project={project} path={path} refName={refName} />
				</div>
			)}
			{split ? (
				<div
					className="grid min-h-0 flex-1 grid-cols-[var(--tree)_minmax(0,1fr)] grid-rows-[minmax(0,1fr)] transition-[grid-template-columns] duration-[260ms] ease-[var(--ease)] motion-reduce:transition-none"
					style={{ "--tree": treeOpen ? "17.25rem" : "0rem" } as CSSProperties}
				>
					<aside
						aria-label={t("projectRepo.files.title")}
						data-testid="repo-tree"
						inert={!treeOpen}
						className="min-w-0 overflow-hidden"
					>
						{treePath && (
							<div className="h-full w-[16.5rem] overflow-hidden rounded-lg border border-border bg-panel">
								<RepoFileTree
									projectId={project.id}
									refName={refName}
									path={treePath}
									source={source}
									onOpen={(p) => navigate(repoFileHref(project.id, p, refName))}
								/>
							</div>
						)}
					</aside>
					<div className="min-w-0 overflow-y-auto rounded-lg">{content}</div>
				</div>
			) : (
				content
			)}
		</div>
	);
}

function Files({ project }: { project: Project }): ReactNode {
	const { t } = useTranslation();
	const params = useParams();
	const [sp] = useSearchParams();
	const split = useBreakpoint() === "expanded";
	// 结尾的 `/`（`…/files/` 或 `…/docs/`）不算一段
	const path = (params["*"] ?? "").replace(/\/+$/, "");
	return (
		<ProjectShell
			project={project}
			wide
			fill={split}
			crumbs={[{ label: t("projectRepo.files.title") }]}
		>
			<RepoGate project={project}>
				{(status) => (
					<FilesBody
						project={project}
						path={path}
						refName={sp.get("ref") || status.baseBranch || ""}
						split={split}
					/>
				)}
			</RepoGate>
		</ProjectShell>
	);
}
