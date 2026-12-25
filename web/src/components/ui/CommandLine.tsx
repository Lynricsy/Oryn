/** 要在终端里执行的命令或要写进文件的内容：等宽原文 + 一键复制。多行内容保留换行，长行折行，不横向滚动。 */
import type { ReactNode } from "react";
import { CopyButton } from "./CopyButton";

export function CommandLine({
	text,
	label,
}: {
	text: string;
	/** 复制按钮的读屏名字 */
	label: string;
}): ReactNode {
	return (
		<div className="flex items-start gap-2">
			<code className="min-w-0 flex-1 wrap-anywhere whitespace-pre-wrap rounded-sm bg-inset px-2 py-1 font-mono text-fg text-xs">
				{text}
			</code>
			<CopyButton text={text} ariaLabel={label} />
		</div>
	);
}
