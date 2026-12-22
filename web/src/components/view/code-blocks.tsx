/**
 * 声明式视图里显示代码与数据的块：`code`、`diff`、`json`，以及不认识的块的文字降级。
 * 都复用现成的画面：对话里的代码块、改动面板的 `PatchView`（只读，不接评审草稿）、工具卡的 `JsonTree`。
 */
import { type ReactNode, useLayoutEffect, useRef, useState } from "react";
import { useTranslation } from "react-i18next";
import type {
	CodeBlock as CodeBlockSpec,
	DiffBlock,
	JsonBlock,
	UnknownBlock,
} from "../../lib/view/spec";
import { JsonTree } from "../../tool-render/parts";
import "../../tool-render/tool-render.css";
import { PatchView } from "../changes/FileDiff";
import { CodeBlock } from "../markdown/Markdown";

export function CodeView({
	block,
	streaming,
}: {
	block: CodeBlockSpec;
	streaming: boolean;
}): ReactNode {
	return (
		// 块间距由视图的 gap 给，去掉代码块自带的上下外边距
		<div className="min-w-0 [&>.md-code]:my-0!">
			<CodeBlock
				code={block.code}
				lang={block.language}
				streaming={streaming}
			/>
		</div>
	);
}

/**
 * `PatchView` 是虚拟列表，需要自己的滚动容器：高度有上限，长行在容器里横向滚动。
 * 虚拟列表在挂载时读 `scrollRef`，而子组件的布局副作用早于父元素的 ref 挂上：同一次提交里挂载会读到 null，
 * 一行都不显示，所以等容器挂好再挂它。
 */
export function DiffView({ block }: { block: DiffBlock }): ReactNode {
	const scrollRef = useRef<HTMLDivElement>(null);
	const [ready, setReady] = useState(false);
	useLayoutEffect(() => setReady(true), []);
	return (
		<div
			ref={scrollRef}
			className="view-tray max-h-[28rem] min-w-0 overflow-auto"
		>
			{ready && (
				<PatchView
					diff={{
						path: "",
						kind: "text",
						patch: block.patch,
						truncated: false,
					}}
					error={null}
					scrollRef={scrollRef}
				/>
			)}
		</div>
	);
}

export function JsonView({ block }: { block: JsonBlock }): ReactNode {
	return (
		<div className="view-tray max-h-[28rem] min-w-0 overflow-auto px-3 py-2">
			{/* `.tv-card` 只为提供 `--tv-*` 配色变量，外框由托盘给 */}
			<div
				className="tv-card"
				style={{ border: 0, background: "transparent", overflow: "visible" }}
			>
				{/* 展开层数只在挂载时读取，流式中 collapsedDepth 晚于 value 到达：变了就重新挂载 */}
				<JsonTree
					key={block.collapsedDepth}
					value={block.value}
					openDepth={block.collapsedDepth}
				/>
			</div>
		</div>
	);
}

/** 不认识的块：淡色写出类型名，下面是原块里的文字（纯文本，不按 Markdown 解析）。 */
export function UnknownView({ block }: { block: UnknownBlock }): ReactNode {
	const { t } = useTranslation();
	return (
		<div className="flex min-w-0 flex-col gap-1 text-xs">
			<p className="m-0 truncate text-faint">
				{t("view.block.unknown", { type: block.original.type })}
			</p>
			{block.text && (
				<p className="m-0 whitespace-pre-wrap text-muted leading-[1.125rem] [overflow-wrap:anywhere]">
					{block.text}
				</p>
			)}
		</div>
	);
}
