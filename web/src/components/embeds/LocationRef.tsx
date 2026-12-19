/**
 * 助手正文里的文件位置（`src/foo.ts:42`）与裸写的 `agent://` / `proc://`（`markdown/refs.ts` 认出，这里渲染）。
 * - 位置：与同一文件的文件引用同款药丸（`RefPill`，文件色调 + 按扩展名的图标），标签是文件名接上原文里的行号部分
 *   （`items.go:51`、`b.tsx:7-9`），悬停看完整路径。线程有 orb 时点开在文件面板以源码打开并跳到该行；只读页（分享）
 *   与流式中的段同样式、不可点。
 * - 进程：线程认得这个名字（`FleetContext`）时是带状态的芯片，否则同 `[文字](agent://…)` 的提及药丸。
 */
import { type ReactNode, useContext } from "react";
import { useTranslation } from "react-i18next";
import { fileGlyph } from "../../lib/composer-glyphs";
import { fileNameOf, resolveLocalPath } from "../../lib/embed-target";
import { threadOrb } from "../../lib/thread-orb";
import { uiStore } from "../../state/ui";
import { FleetChip, FleetContext, resolveRun } from "../transcript/fleet";
import { CoreRef } from "./CoreRef";
import type { EmbedEnv } from "./env";
import { RefPill } from "./RefParts";

export function LocationRef({
	env,
	path,
	line,
	text,
	live,
}: {
	env: EmbedEnv;
	path: string;
	line: number;
	text: string;
	live: boolean;
}): ReactNode {
	const { t } = useTranslation();
	// 相对路径按会话工作目录解析；不知道工作目录时不可点（不为一个药丸去问 orb）
	const abs = resolveLocalPath(path, env.cwd);
	const clickable =
		!env.readOnly && !live && abs !== null && threadOrb(env.threadId) !== null;
	const name = fileNameOf(path);
	// 原文以路径开头（`refs.ts`），其后的 `:42` / `:7-9` / `:3:7` / `:108,234` 原样保留
	const label = text.startsWith(path) ? name + text.slice(path.length) : text;
	const full = abs ?? path;
	return (
		<RefPill
			marker="location"
			g={{ glyph: fileGlyph(name) }}
			label={label}
			title={
				clickable ? `${full}\n${t("markdown.openAtLine", { line })}` : full
			}
			tone="file"
			onOpen={
				clickable
					? () => uiStore.getState().openFile(env.threadId, abs, line)
					: undefined
			}
		/>
	);
}

/** 同名任务有多次运行时定不下是哪一次（不知道回复时间），按提及药丸显示。 */
export function ProcRef({
	id,
	url,
	live,
}: {
	id: string;
	url: string;
	live: boolean;
}): ReactNode {
	const fleet = useContext(FleetContext);
	const item = live ? undefined : fleet?.items.get(id);
	const run = item ? resolveRun(item, undefined) : undefined;
	if (fleet && item && run)
		return <FleetChip name={id} kind={item.kind} run={run} fleet={fleet} />;
	// `proc://` 不是 Core 的提及 scheme，认不出时同 `agent://`；标签是名字，悬停看完整地址
	return (
		<CoreRef url={url.replace(/^proc:/, "agent:")} text={id} solo={false} />
	);
}
