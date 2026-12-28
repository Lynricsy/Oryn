/**
 * 文件引用（M51）：`[文字](本地路径)`（目标是媒体且独占一段时改为内嵌预览，见 `index.tsx`），以及目标不是媒体的 `![说明](本地路径)`。
 * - 句中：药丸（按扩展名的 Nerd Font 图标 + 文字；agent 没写文字时用文件名），点开在文件面板打开；文件库里的文件点一下就下载。
 * - 独占一段：卡片（类型图标、文件名、所在目录、大小（stat 拿得到才显示），「打开」「下载」）；文件库里的文件是「预览」「下载」。
 * 只读页（分享）不活读：药丸与卡片都只显示文字，不可点、不发请求。流式中的段只出药丸。
 */
import { useQuery } from "@tanstack/react-query";
import { lazy, type ReactNode, Suspense, useState } from "react";
import { useTranslation } from "react-i18next";
import { useAssetUrls } from "../../lib/asset-urls";
import { fileGlyph } from "../../lib/composer-glyphs";
import { fileNameOf } from "../../lib/embed-target";
import { orbFileSource, parentPath } from "../../lib/file-source";
import { formatBytes } from "../../lib/format";
import { threadOrb } from "../../lib/thread-orb";
import { uiStore } from "../../state/ui";
import { Icon, type IconName } from "../ui/icons";
import { type EmbedEnv, snapshotOf, useLocalFile } from "./env";
import { CARD_ACTION, RefCard, RefPill } from "./RefParts";
import { SourceNote } from "./SourceNote";

// 查看器连着编辑器与各种文档解析，点开才加载
const FilePreviewDialog = lazy(() => import("./FilePreviewDialog"));

export function FileRef({
	env,
	target,
	paths,
	text,
	solo,
	live,
}: {
	env: EmbedEnv;
	/** agent 写的原始目标（快照按它对号）；不是正文里的链接时不给 */
	target?: string;
	/** 目标可能指的路径（未解析，`localPaths`） */
	paths: readonly string[];
	/** agent 写的文字；空串时用文件名 */
	text: string;
	solo: boolean;
	live: boolean;
}): ReactNode {
	const { t } = useTranslation();
	const active = !env.readOnly && !live;
	const assets = useAssetUrls();
	const snap = target?.startsWith("~/library/")
		? snapshotOf(env, target)
		: undefined;
	// 没有可供活读的文件系统：主线发言、Space 协调者的回复
	const snapshotOnly = env.snapshotOnly || env.libraryOnly;
	const local = !snapshotOnly && !snap;
	const libraryUrl = target && env.libraryUrl?.(target);
	const file = useLocalFile(
		env,
		paths,
		active && local,
		active && (!!snap || !!libraryUrl),
	);
	const path = file.path ?? file.written;
	const name = fileNameOf(file.written);
	const download = !active
		? undefined
		: snap
			? assets.blob(snap.sha256)
			: libraryUrl;
	const [previewing, setPreviewing] = useState(false);
	// 预览要知道大小：没有快照的（房间里的文件库文件）只给下载
	const open =
		snap && download
			? () => setPreviewing(true)
			: active && local && file.path && !file.pending
				? () => uiStore.getState().openFile(env.threadId, file.path ?? "")
				: undefined;
	const missing = snapshotOnly && !snap && !download && !live;
	// Space 协调者的回复：触屏没有悬停提示，原因写在标签后面；与媒体同一句，不区分原因，也不写路径
	const blocked = missing && env.libraryOnly;
	if (!solo || live || missing) {
		const pill = (
			<RefPill
				marker="file"
				g={{ glyph: fileGlyph(name) }}
				label={text || name}
				title={blocked ? t("embed.libraryOnly") : snap ? name : path}
				tone="file"
				href={download}
				download={download ? name : undefined}
				unavailable={missing}
				onOpen={open}
			/>
		);
		// 说明放在药丸外面随正文换行：窄屏上放在里面会把文件名挤没
		return blocked ? (
			<>
				{pill}
				<span className="text-faint text-xs">{t("embed.libraryOnlyNote")}</span>
			</>
		) : (
			pill
		);
	}
	return (
		<>
			<FileCard
				env={env}
				name={name}
				path={path}
				resolved={local && file.path !== null && !file.pending}
				url={download ?? file.url}
				snapshotSize={snap?.size}
				sourceThreadId={snap?.sourceThreadId}
				onOpen={open}
				openLabel={t(download ? "embed.preview" : "embed.open")}
				openIcon={download ? "eye" : "folderOpen"}
				downloadLabel={t("embed.download")}
			/>
			{previewing && snap && download && (
				<Suspense>
					<FilePreviewDialog
						name={name}
						size={snap.size}
						url={download}
						onClose={() => setPreviewing(false)}
					/>
				</Suspense>
			)}
		</>
	);
}

function FileCard({
	env,
	name,
	path,
	resolved,
	url,
	snapshotSize,
	sourceThreadId,
	onOpen,
	openLabel,
	openIcon,
	downloadLabel,
}: {
	env: EmbedEnv;
	name: string;
	path: string;
	resolved: boolean;
	url: string | null;
	snapshotSize?: number;
	sourceThreadId?: string;
	onOpen?(): void;
	openLabel: string;
	openIcon: IconName;
	downloadLabel: string;
}): ReactNode {
	const orb = resolved && !env.readOnly ? threadOrb(env.threadId) : null;
	const stat = useQuery({
		queryKey: ["embed-stat", orb?.orbId, env.threadId, path],
		queryFn: () =>
			orb
				? orbFileSource(orb.orbId, env.threadId, {
						offline: orb.offline,
					}).stat(path)
				: null,
		enabled: orb !== null,
		staleTime: 30_000,
		retry: false,
	});
	const size = snapshotSize ?? stat.data?.size;
	const dir = snapshotSize === undefined ? parentPath(path) : null;
	return (
		<RefCard
			marker="file"
			g={{ glyph: fileGlyph(name) }}
			title={name}
			detail={
				<>
					{dir && dir !== path ? dir : null}
					{typeof size === "number" && (
						<span className="tabular-nums">
							{dir ? " · " : ""}
							{formatBytes(size)}
						</span>
					)}
					{sourceThreadId && (
						<>
							{" · "}
							<SourceNote threadId={sourceThreadId} />
						</>
					)}
				</>
			}
			hint={path}
			tone="file"
			actions={
				onOpen || url ? (
					<>
						{onOpen && (
							<button type="button" className={CARD_ACTION} onClick={onOpen}>
								<Icon name={openIcon} size={13} />
								{openLabel}
							</button>
						)}
						{url && (
							<a
								className={CARD_ACTION}
								href={url}
								download={name}
								aria-label={`${downloadLabel} ${name}`}
							>
								<Icon name="download" size={13} />
								{downloadLabel}
							</a>
						)}
					</>
				) : undefined
			}
		/>
	);
}
