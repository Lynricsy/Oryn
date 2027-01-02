/**
 * 全局助手文件库面板（M13 4.7，R24）：列出本对话的文件与库内共享的文件（可切到全部），每行显示名称、大小、
 * 来源（上传 / 助手保存 / orb）、可见范围标记、所属对话与来源线程、时间；可预览（复用 `FileViewer`，只读）、
 * 下载、切换共享 / 仅此对话、删除（确认后）、Office 文件「转为 artifact」（归属本对话，完成后 toast 带「打开」）。
 * 上传只走输入框的附件（R19），面板不另设上传。
 */
import { type ReactNode, useMemo, useState } from "react";
import { useTranslation } from "react-i18next";
import { Link, useNavigate } from "react-router";
import { rawFetch } from "../../api/client";
import {
	type AssistantFile,
	assistantFileContentUrl,
	useAssistantFiles,
	useDeleteAssistantFile,
	useSetAssistantFileScope,
} from "../../api/library-queries";
import { downloadUrl } from "../../lib/artifacts/download";
import {
	isLegacyOfficeName,
	officeTypeOfName,
} from "../../lib/artifacts/office/formats";
import { confirmAction } from "../../lib/confirm";
import type { FileSource } from "../../lib/file-source";
import { formatBytes, formatDateTime } from "../../lib/format";
import { rasterMime } from "../../lib/image-src";
import {
	anchorOf,
	openShareSheet,
	SHARE_MAX_BYTES,
} from "../../lib/share-sheet";
import { storedFileSource } from "../../lib/stored-file-source";
import { parseTitleCard } from "../../lib/title";
import { useBreakpoint } from "../../lib/viewport";
import { useIndex } from "../../state/stores";
import { showToast } from "../../state/toasts";
import { FileViewer } from "../files/FileViewer";
import { useFileToArtifact } from "../files/to-artifact";
import { Badge } from "../ui/data";
import { FileTypeIcon } from "../ui/FileTypeIcon";
import { ImageViewer, type LightboxImage } from "../ui/ImageViewer";
import {
	describeError,
	EmptyState,
	ErrorText,
	IconButton,
	Menu,
	type MenuItem,
	tabClass,
} from "../ui/primitives";
import { LoadError, Skeleton } from "../ui/QueryState";

/** 单个库文件的只读来源：`FileViewer` 以文件名为路径读取它。 */
function libraryFileSource(file: AssistantFile): FileSource {
	return storedFileSource({
		id: `library:${file.id}`,
		name: file.name,
		size: file.size,
		mtime: file.createdAt,
		mime: file.mime,
		url: assistantFileContentUrl(file.id),
	});
}

/** 取回文件交给系统分享面板（M52）；失败时 toast 提示。 */
async function shareFile(file: AssistantFile, anchor?: DOMRect) {
	try {
		const blob = await (
			await rawFetch(assistantFileContentUrl(file.id))
		).blob();
		await openShareSheet({
			files: [{ name: file.name, blob }],
			anchor,
		});
	} catch (e) {
		showToast({
			tone: "err",
			text: e instanceof Error ? e.message : String(e),
		});
	}
}

const SOURCE_ICON = {
	upload: "upload",
	assistant: "sparkle",
	orb: "box",
} as const;

/** 线程标题链接：助手对话进 `/assistant/<id>`，其它线程进 `/t/<id>`；索引里没有（已删除）时只显示 id 前缀。 */
function ThreadRef({
	threadId,
	assistant,
}: {
	threadId: string;
	assistant: boolean;
}): ReactNode {
	const { t } = useTranslation();
	const th = useIndex((s) => s.threads[threadId]);
	const title = th
		? parseTitleCard(th.title).text || t("assistant.untitled")
		: threadId.slice(0, 12);
	return (
		<Link
			to={assistant ? `/assistant/${threadId}` : `/t/${threadId}`}
			className="min-w-0 max-w-48 truncate text-accent-ink hover:underline"
			title={title}
		>
			{title}
		</Link>
	);
}

function FileRow({
	file,
	threadId,
	busy,
	imageThumb,
	onPreview,
	onOpenImage,
	onToggleShared,
	onDelete,
	onToArtifact,
}: {
	file: AssistantFile;
	threadId: string;
	busy: boolean;
	imageThumb?: string;
	onPreview(): void;
	onOpenImage?: () => void;
	onToggleShared(): void;
	onDelete(): void;
	onToArtifact?(): void;
}): ReactNode {
	const { t } = useTranslation();
	const compact = useBreakpoint() === "compact";
	const shared = file.scope === "shared";
	const download = () =>
		downloadUrl(assistantFileContentUrl(file.id), file.name);
	const scopeLabel = t(
		shared ? "library.makeConversation" : "library.makeShared",
	);
	const menu: MenuItem[] = [
		{
			key: "download",
			icon: "download",
			label: t("library.download"),
			onSelect: download,
		},
		...(file.size <= SHARE_MAX_BYTES
			? [
					{
						key: "share",
						icon: "systemShare" as const,
						label: t("shareSheet.action"),
						onSelect: () => void shareFile(file),
					},
				]
			: []),
		...(onToArtifact
			? [
					{
						key: "toArtifact",
						icon: "fileText" as const,
						label: t("files.actions.toArtifact"),
						disabled: busy,
						onSelect: onToArtifact,
					},
				]
			: []),
		{
			key: "scope",
			icon: "share",
			label: scopeLabel,
			disabled: busy,
			onSelect: onToggleShared,
		},
		{
			key: "delete",
			icon: "trash",
			label: t("library.delete"),
			danger: true,
			disabled: busy,
			onSelect: onDelete,
		},
	];
	return (
		<li
			aria-label={file.name}
			className="flex flex-wrap items-center gap-x-3 gap-y-1 py-2 text-sm"
		>
			{imageThumb && onOpenImage ? (
				<button
					type="button"
					onClick={onOpenImage}
					aria-label={`${file.name} — ${t("image.lightbox.fullscreen")}`}
					title={t("image.lightbox.fullscreen")}
					className="h-8 w-8 shrink-0 cursor-zoom-in overflow-hidden rounded-md border border-border bg-inset focus-visible:outline-2 focus-visible:outline-[var(--ring)] focus-visible:outline-offset-2"
				>
					<img
						src={imageThumb}
						alt={file.name}
						loading="lazy"
						className="h-full w-full object-cover"
					/>
				</button>
			) : (
				<span className="grid h-8 w-8 shrink-0 place-items-center rounded-md border border-border bg-inset">
					<FileTypeIcon name={file.name} mime={file.mime} size={18} />
				</span>
			)}
			<span className="min-w-0 flex-1">
				<button
					type="button"
					onClick={onOpenImage ?? onPreview}
					className="block max-w-full truncate text-left font-medium hover:underline"
					title={file.name}
				>
					{file.name}
				</button>
				<span className="mt-0.5 flex flex-wrap items-center gap-x-2 gap-y-0.5 text-faint text-xs tabular-nums">
					<Badge>{formatBytes(file.size)}</Badge>
					<Badge icon={SOURCE_ICON[file.source]}>
						{t(`library.source.${file.source}`)}
					</Badge>
					<span data-testid="scope">
						<Badge icon={shared ? "share" : "lock"}>
							{t(
								shared ? "library.scope.shared" : "library.scope.conversation",
							)}
						</Badge>
					</span>
					<span>{formatDateTime(file.createdAt)}</span>
				</span>
				{(file.threadId || file.sourceThreadId) && (
					<span className="mt-0.5 flex flex-wrap items-center gap-x-3 gap-y-0.5 text-faint text-xs">
						{file.threadId && (
							<span className="flex min-w-0 items-center gap-1">
								{t("library.conversation")}
								{file.threadId === threadId ? (
									<span className="text-muted">
										{t("library.thisConversation")}
									</span>
								) : (
									<ThreadRef threadId={file.threadId} assistant />
								)}
							</span>
						)}
						{file.sourceThreadId && (
							<span className="flex min-w-0 items-center gap-1">
								{t("library.sourceThread")}
								<ThreadRef threadId={file.sourceThreadId} assistant={false} />
							</span>
						)}
					</span>
				)}
			</span>
			<span className="ml-auto flex shrink-0 items-center gap-0.5 pointer-coarse:gap-2">
				<IconButton
					icon="eye"
					label={t("library.preview")}
					onClick={onPreview}
				/>
				{compact ? (
					// 手机上只留打开，其余收进菜单：大小、日期与来源才放得下
					<Menu
						items={menu}
						trigger={(p) => (
							<IconButton
								busy={busy}
								{...p}
								icon="more"
								label={t("files.actions.more", { name: file.name })}
							/>
						)}
					/>
				) : (
					<>
						<IconButton
							icon="download"
							label={t("library.download")}
							onClick={download}
						/>
						{file.size <= SHARE_MAX_BYTES && (
							<IconButton
								icon="systemShare"
								data-testid="library-share"
								label={t("shareSheet.action")}
								onClick={(e) => void shareFile(file, anchorOf(e.currentTarget))}
							/>
						)}
						{onToArtifact && (
							<IconButton
								icon="fileText"
								pending={busy}
								label={t("files.actions.toArtifact")}
								onClick={onToArtifact}
							/>
						)}
						<IconButton
							icon="share"
							active={shared}
							pending={busy}
							label={scopeLabel}
							onClick={onToggleShared}
						/>
						<IconButton
							icon="trash"
							pending={busy}
							label={t("library.delete")}
							className="hover:text-err"
							onClick={onDelete}
						/>
					</>
				)}
			</span>
		</li>
	);
}

function Preview({
	file,
	onBack,
	onToArtifact,
}: {
	file: AssistantFile;
	onBack(): void;
	onToArtifact(): void;
}): ReactNode {
	const source = useMemo(() => libraryFileSource(file), [file]);
	return (
		<div className="-mx-(--dialog-x) h-[60dvh] min-h-72 border-border border-y">
			<FileViewer
				source={source}
				path={file.name}
				readOnly
				onBack={onBack}
				onDownload={() =>
					downloadUrl(assistantFileContentUrl(file.id), file.name)
				}
				onToArtifact={onToArtifact}
			/>
		</div>
	);
}

export function LibraryPanel({ threadId }: { threadId: string }): ReactNode {
	const { t } = useTranslation();
	const navigate = useNavigate();
	const [showAll, setShowAll] = useState(false);
	const [previewing, setPreviewing] = useState<AssistantFile | null>(null);
	const [lightboxIndex, setLightboxIndex] = useState<number | null>(null);
	const [converting, setConverting] = useState<string | null>(null);
	const q = useAssistantFiles(showAll ? undefined : threadId);
	const setScope = useSetAssistantFileScope();
	const remove = useDeleteAssistantFile();
	const fileToArtifact = useFileToArtifact();
	const pendingId = setScope.isPending
		? setScope.variables?.id
		: remove.isPending
			? remove.variables
			: (converting ?? undefined);
	const toArtifact = (f: AssistantFile) => {
		setConverting(f.id);
		fileToArtifact({
			url: libraryFileSource(f).downloadUrl(f.name),
			name: f.name,
			size: f.size,
			threadId,
		})
			.then(
				(a) =>
					showToast({
						text: t("files.toArtifactDone", { title: a.title }),
						action: {
							label: t("artifacts.menu.open"),
							run: () => navigate(`/artifacts/${a.id}`),
							leaves: true,
						},
					}),
				(e: unknown) =>
					showToast({
						tone: "err",
						text: t("files.toArtifactFailed", { reason: describeError(e, t) }),
					}),
			)
			.finally(() => setConverting(null));
	};
	if (previewing)
		return (
			<Preview
				file={previewing}
				onBack={() => setPreviewing(null)}
				onToArtifact={() => toArtifact(previewing)}
			/>
		);
	const list = q.data ?? [];
	const gallery: LightboxImage[] = [];
	const galleryIndexById = new Map<string, number>();
	for (const f of list) {
		if (rasterMime(f.mime)) {
			galleryIndexById.set(f.id, gallery.length);
			gallery.push({
				src: assistantFileContentUrl(f.id, true),
				alt: f.name,
				caption: f.name,
				filename: f.name,
			});
		}
	}
	return (
		<div className="flex flex-col gap-2">
			<div className="flex items-center gap-0.5">
				<button
					type="button"
					aria-pressed={!showAll}
					className={`${tabClass(!showAll)} ${!showAll ? "bg-hover" : ""}`}
					onClick={() => setShowAll(false)}
				>
					{t("library.filter.visible")}
				</button>
				<button
					type="button"
					aria-pressed={showAll}
					className={`${tabClass(showAll)} ${showAll ? "bg-hover" : ""}`}
					onClick={() => setShowAll(true)}
				>
					{t("library.filter.all")}
				</button>
			</div>
			{q.isPending && <Skeleton variant="rows" />}
			<LoadError query={q} />
			<ErrorText error={setScope.error ?? remove.error} />
			{q.isSuccess && list.length === 0 && (
				<EmptyState icon="folder" title={t("library.empty")}>
					{t("library.hint")}
				</EmptyState>
			)}
			<ul className="flex flex-col divide-y divide-border">
				{list.map((f) => {
					const gIdx = galleryIndexById.get(f.id);
					const previewImg = gIdx !== undefined ? gallery[gIdx] : undefined;
					return (
						<FileRow
							key={f.id}
							file={f}
							threadId={threadId}
							busy={pendingId === f.id}
							imageThumb={previewImg?.src}
							onPreview={() => setPreviewing(f)}
							onOpenImage={
								gIdx !== undefined ? () => setLightboxIndex(gIdx) : undefined
							}
							onToggleShared={() =>
								setScope.mutate({
									id: f.id,
									scope: f.scope === "shared" ? "conversation" : "shared",
								})
							}
							onDelete={async () => {
								if (
									await confirmAction({
										title: t("library.deleteConfirm", { name: f.name }),
										body: t("library.deleteConfirmBody"),
										action: t("common.delete"),
										danger: true,
									})
								)
									remove.mutate(f.id);
							}}
							onToArtifact={
								officeTypeOfName(f.name) !== null || isLegacyOfficeName(f.name)
									? () => toArtifact(f)
									: undefined
							}
						/>
					);
				})}
			</ul>
			{list.length > 0 && (
				<p className="text-faint text-xs">{t("library.hint")}</p>
			)}
			{lightboxIndex !== null && gallery.length > 0 && (
				<ImageViewer
					images={gallery}
					initialIndex={lightboxIndex}
					onClose={() => setLightboxIndex(null)}
				/>
			)}
		</div>
	);
}
