/**
 * 文件引用（M51）：`[文字](本地路径)`（目标是媒体且独占一段时改为内嵌预览，见 `index.tsx`），以及目标不是媒体的 `![说明](本地路径)`。
 * - 句中：药丸（按扩展名的 Nerd Font 图标 + 文字；agent 没写文字时用文件名），点开在文件面板打开。
 * - 独占一段：卡片（类型图标、文件名、所在目录、大小（stat 拿得到才显示），「打开」「下载」）。
 * 只读页（分享）不活读：药丸与卡片都只显示文字，不可点、不发请求。流式中的段只出药丸。
 */
import { useQuery } from "@tanstack/react-query";
import type { ReactNode } from "react";
import { useTranslation } from "react-i18next";
import { fileGlyph } from "../../lib/composer-glyphs";
import { fileNameOf } from "../../lib/embed-target";
import { orbFileSource, parentPath } from "../../lib/file-source";
import { formatBytes } from "../../lib/format";
import { threadOrb } from "../../lib/thread-orb";
import { uiStore } from "../../state/ui";
import { Icon } from "../ui/icons";
import { type EmbedEnv, useLocalFile } from "./env";
import { CARD_ACTION, RefCard, RefPill } from "./RefParts";

export function FileRef({
	env,
	path,
	text,
	solo,
	live,
}: {
	env: EmbedEnv;
	/** 目标的路径部分（未解析） */
	path: string;
	/** agent 写的文字；空串时用文件名 */
	text: string;
	solo: boolean;
	live: boolean;
}): ReactNode {
	const { t } = useTranslation();
	const active = !env.readOnly && !live;
	const file = useLocalFile(env, path, active);
	const name = fileNameOf(path);
	const open =
		active && file.path
			? () => uiStore.getState().openFile(env.threadId, file.path ?? "")
			: undefined;
	if (!solo || live)
		return (
			<RefPill
				marker="file"
				g={{ glyph: fileGlyph(name) }}
				label={text || name}
				title={file.path ?? path}
				tone="file"
				onOpen={open}
			/>
		);
	return (
		<FileCard
			env={env}
			name={name}
			path={file.path ?? path}
			resolved={file.path !== null}
			url={file.url}
			onOpen={open}
			openLabel={t("embed.open")}
			downloadLabel={t("embed.download")}
		/>
	);
}

function FileCard({
	env,
	name,
	path,
	resolved,
	url,
	onOpen,
	openLabel,
	downloadLabel,
}: {
	env: EmbedEnv;
	name: string;
	path: string;
	resolved: boolean;
	url: string | null;
	onOpen?(): void;
	openLabel: string;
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
	const size = stat.data?.size;
	const dir = parentPath(path);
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
				</>
			}
			hint={path}
			tone="file"
			actions={
				onOpen || url ? (
					<>
						{onOpen && (
							<button type="button" className={CARD_ACTION} onClick={onOpen}>
								<Icon name="folderOpen" size={13} />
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
