/**
 * 等主人批的一条命令：`$` 加上色的原文，长行折行、不横向滚动。只在空格处断；折下来的部分往里缩，左边一条淡竖线，
 * 和新的一行分得开。颜色没加载好时排版完全一样，只差颜色。复制出来和原文一字不差。
 * 对话里的工具卡另有自己的样子（`tool-render/parts.tsx` 的 `CommandLine`）。
 */
import { type CSSProperties, type ReactNode, useMemo } from "react";
import { useHighlightedLines } from "../../lib/highlight";
import {
	clipSegments,
	escapeHtml,
	indentOf,
	keepWords,
	shellSegments,
} from "../../lib/shell-layout";
import "./shell-command.css";

export function ShellCommand({
	command,
	shown = command.length,
}: {
	command: string;
	/** 只露出前几个字（收着时） */
	shown?: number;
}): ReactNode {
	const parts = useMemo(
		() => clipSegments(shellSegments(command), shown),
		[command, shown],
	);
	return (
		<div className="flex gap-2 font-mono text-xs leading-relaxed">
			<span className="shrink-0 select-none text-accent-ink">$</span>
			<code data-command="" className="min-w-0 flex-1">
				{parts.map((p, i) => (
					// biome-ignore lint/suspicious/noArrayIndexKey: 各段按次序拼成一条命令，没有自己的身份
					<Lines key={i} text={p.text} shell={p.shell} />
				))}
			</code>
		</div>
	);
}

function Lines({ text, shell }: { text: string; shell: boolean }): ReactNode {
	const colored = useHighlightedLines(
		shell ? text : "",
		shell ? "oryn-command" : null,
	);
	const lines = useMemo(() => {
		const raw = text.split("\n");
		// 一段以换行结尾：后面那个空行属于下一段
		const last = raw.at(-1) === "" ? raw.length - 1 : raw.length;
		return raw.slice(0, last).map((line, i) => ({
			indent: indentOf(line),
			html: `${keepWords(line, colored?.[i] ?? escapeHtml(line))}${i < raw.length - 1 ? "\n" : ""}`,
		}));
	}, [text, colored]);
	return lines.map((l, i) => (
		<span
			// biome-ignore lint/suspicious/noArrayIndexKey: 行没有自己的身份
			key={i}
			className="cmd-line"
			style={
				l.indent > 0
					? ({ "--cmd-lead": `${l.indent}ch` } as CSSProperties)
					: undefined
			}
			// biome-ignore lint/security/noDangerouslySetInnerHtml: 内容由 highlight.js 或 `escapeHtml` 转义过
			dangerouslySetInnerHTML={{ __html: l.html }}
		/>
	));
}
