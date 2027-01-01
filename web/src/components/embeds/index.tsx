/**
 * 助手正文的内嵌与引用（M51）：把 `EmbedEnv` 变成 `Markdown` 的 `embeds` 能力。
 * 目标分类见 `lib/embed-target`；规则见 `docs/plan-m51.md` 契约 1：
 * - `![说明](本地媒体)` 与 http(s) 视频 / 音频：内嵌（`EmbedMedia`）；其它 http(s) 图片维持原样。
 * - `[文字](本地媒体)` 独占一段（含表格格子、列表项）时同样内嵌预览（同 `$$IMG<n>$$`）；只读页没有快照时不活读，仍是文件引用。
 * - `![说明](本地非媒体)`、其余 `[文字](本地路径)`：文件引用（`FileRef`）。
 * - `oryn://`：控制面对象（`ObjectRef`）；Core 内部地址：提及药丸（`CoreRef`）；`$$…$$`：原子（`AtomRef`）。
 * - 其它目标（http(s) 链接、mailto、锚点…）走 Markdown 的缺省渲染。
 */
import { useMemo } from "react";
import type { Entry } from "../../api/client";
import { classifyTarget } from "../../lib/embed-target";
import type { MarkdownEmbeds } from "../markdown/Markdown";
import { AtomRef } from "./AtomRef";
import {
	type AtomTable,
	atomsBefore,
	EMPTY_ATOMS,
	entryEmbedsOf,
	sessionCwdBefore,
} from "./atoms";
import { CoreRef } from "./CoreRef";
import { EmbedMedia } from "./EmbedMedia";
import { type EmbedEnv, snapshotOf } from "./env";
import { FileRef } from "./FileRef";
import { LocationRef, ProcRef } from "./LocationRef";
import { ObjectRef } from "./ObjectRef";

export type { EmbedEnv } from "./env";

export function markdownEmbeds(env: EmbedEnv): MarkdownEmbeds {
	return {
		link({ target, text, solo, live }) {
			const t = classifyTarget(target);
			switch (t.kind) {
				case "local":
					if (solo && t.media && (!env.readOnly || snapshotOf(env, target)))
						return (
							<EmbedMedia
								env={env}
								target={target}
								source={{ kind: "local", paths: t.paths }}
								media={t.media}
								alt={text}
								solo
								live={live}
							/>
						);
					return (
						<FileRef
							env={env}
							target={target}
							paths={t.paths}
							text={text}
							solo={solo}
							live={live}
						/>
					);
				case "oryn":
					return (
						<ObjectRef
							env={env}
							target={target}
							text={text}
							solo={solo}
							live={live}
						/>
					);
				case "core":
					return <CoreRef url={t.url} text={text} solo={solo && !live} />;
				default:
					return undefined;
			}
		},
		image({ target, alt, title, solo, live, eager }) {
			const t = classifyTarget(target);
			if (t.kind === "local") {
				if (t.media)
					return (
						<EmbedMedia
							env={env}
							target={target}
							source={{ kind: "local", paths: t.paths }}
							media={t.media}
							alt={alt}
							title={title}
							solo={solo}
							live={live}
							eager={eager}
						/>
					);
				return (
					<FileRef
						env={env}
						target={target}
						paths={t.paths}
						text={alt}
						solo={solo}
						live={live}
					/>
				);
			}
			if (t.kind === "http" && t.media && t.media.kind !== "image")
				return (
					<EmbedMedia
						env={env}
						target={target}
						source={{ kind: "http", url: t.url }}
						media={t.media}
						alt={alt}
						title={title}
						solo={solo}
						live={live}
					/>
				);
			if (t.kind === "oryn")
				return (
					<ObjectRef
						env={env}
						target={target}
						text={alt}
						solo={solo}
						live={live}
					/>
				);
			if (t.kind === "core")
				return <CoreRef url={t.url} text={alt} solo={solo && !live} />;
			return undefined;
		},
		atom({ name, solo, live, eager }) {
			return (
				<AtomRef env={env} name={name} solo={solo} live={live} eager={eager} />
			);
		},
		location({ path, line, text, live }) {
			return (
				<LocationRef
					env={env}
					path={path}
					line={line}
					text={text}
					live={live}
				/>
			);
		},
		proc({ id, url, live }) {
			return <ProcRef id={id} url={url} live={live} />;
		},
	};
}

/** 正文里可能有回指令牌时才扫用户消息（绝大多数助手正文没有）。 */
const MAYBE_ATOM = /\$\$(?:IMG|VID|ATT|MDL|SEC)[1-9]/;

/**
 * 一条助手消息正文的 `embeds` 能力：快照、原子与会话工作目录取自转录条目（`entries` 只在条目增减时变，
 * 流式增量不会让它重算）。结果按这些输入 memo，`Markdown` 的 memo 因此不被击穿。
 */
export function useMarkdownEmbeds({
	entries,
	entryId,
	snapshotOnly,
	libraryOnly,
	libraryUrl,
	compact,
	text,
	threadId,
	threadCwd,
	readOnly,
	openArtifact,
	openFile,
	passive,
}: {
	entries: readonly Entry[];
	entryId?: string;
	snapshotOnly: boolean;
	/** Space 协调者的回复（见 `EmbedEnv.libraryOnly`） */
	libraryOnly: boolean;
	/** 见 `EmbedEnv.libraryUrl`；要求引用稳定 */
	libraryUrl?(target: string): string | undefined;
	compact?: boolean;
	text: string;
	threadId: string;
	threadCwd?: string;
	readOnly: boolean;
	openArtifact?(id: string): void;
	/** 见 `EmbedEnv.openFile`；要求引用稳定 */
	openFile?(path: string, line?: number): void;
	/** 见 `EmbedEnv.passive` */
	passive?: boolean;
}): MarkdownEmbeds {
	const wantsAtoms = MAYBE_ATOM.test(text);
	const atoms: AtomTable = useMemo(
		() => (wantsAtoms ? atomsBefore(entries, entryId) : EMPTY_ATOMS),
		[wantsAtoms, entries, entryId],
	);
	const snapshots = useMemo(
		() => entryEmbedsOf(entries, entryId),
		[entries, entryId],
	);
	const sessionCwd = useMemo(
		() => sessionCwdBefore(entries, entryId),
		[entries, entryId],
	);
	const cwd = sessionCwd ?? threadCwd;
	return useMemo(
		() =>
			markdownEmbeds({
				threadId,
				cwd,
				readOnly,
				snapshots,
				snapshotOnly,
				libraryOnly,
				libraryUrl,
				compact,
				atoms,
				openArtifact,
				openFile,
				passive,
			}),
		[
			threadId,
			cwd,
			readOnly,
			snapshots,
			snapshotOnly,
			libraryOnly,
			libraryUrl,
			compact,
			atoms,
			openArtifact,
			openFile,
			passive,
		],
	);
}
