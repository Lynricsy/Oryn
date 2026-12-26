/** 对话里的完整提问：说明、表格、图片与引用都在原来的位置，题目与选项沿用提问工具卡的样子；答完后直接在原选项上标出选了哪个。 */
import { type ReactNode, useMemo } from "react";
import { useTranslation } from "react-i18next";
import {
	type AskFormBlock,
	type AskFormField,
	parseAskHtml,
	type RichNode,
	richNodesToPlainText,
	splitOptionLabel,
} from "../../lib/ask-form";
import { optionParts } from "../../lib/ask-refs";
import { AskMark, askOptionClass } from "../../tool-render/tools/ask";
import type { AskReceipt, ToolRenderHost } from "../../tool-render/types";
import {
	AskDetails,
	AskScope,
	OptionMedia,
	RichContent,
	RichText,
	StaticBlock,
} from "./AskRich";

function RecordField({
	field,
	index,
	title,
	receipt,
}: {
	field: AskFormField;
	index: number;
	title: readonly RichNode[];
	receipt: AskReceipt | undefined;
}): ReactNode {
	const { t } = useTranslation();
	const choice = field.kind === "choice" ? field : null;
	const multi = choice?.multi === true && !choice.standalone;
	return (
		<div className="tv-ask-q">
			<span className="tv-ask-num">{index}</span>
			<div className="tv-ask-qbody">
				{(title.length > 0 || multi) && (
					<div className="tv-ask-qtext">
						<RichContent nodes={title} />
						{multi && (
							<span className="tv-ask-kind">{t("toolRender.ask.multi")}</span>
						)}
					</div>
				)}
				{choice ? (
					<ul className="tv-ask-opts">
						{choice.options.map((opt, i) => {
							const { text, media } = optionParts(opt.label);
							const split = text.every((n) => n.kind === "text")
								? splitOptionLabel(richNodesToPlainText(text))
								: null;
							return (
								// biome-ignore lint/suspicious/noArrayIndexKey: 选项次序固定，值可能重复
								<li key={i} className={askOptionClass(receipt?.picked.has(i))}>
									<AskMark
										kind={choice.multi ? "multi" : "single"}
										on={receipt?.picked.has(i) === true}
									/>
									<span className="tv-ask-opt-text">
										{split ? (
											<RichText text={split.title} option />
										) : (
											<RichContent nodes={text} option />
										)}
										{split?.description && (
											<span className="tv-ask-hint">
												<RichText text={split.description} option />
											</span>
										)}
										<OptionMedia media={media} className="py-1" />
									</span>
									{opt.checked && !choice.standalone && (
										<span className="tv-ask-rec">
											{t("toolRender.ask.recommended")}
										</span>
									)}
								</li>
							);
						})}
					</ul>
				) : (
					!receipt && <div className="tv-ask-blank" aria-hidden="true" />
				)}
				{receipt?.said}
			</div>
		</div>
	);
}

export function AskRecord({
	threadId,
	toolCallId,
	html,
	answered,
	openArtifact,
}: {
	threadId: string;
	toolCallId: string;
	html: string;
	answered?: Parameters<NonNullable<ToolRenderHost["askRecord"]>>[1];
	openArtifact?(id: string): void;
}): ReactNode {
	const doc = useMemo(() => parseAskHtml(html), [html]);
	if (!doc) return answered?.fallback ?? null;
	const names = new Set(doc.fields.map((f) => f.name));
	if (answered && [...answered.receipts.keys()].some((n) => !names.has(n)))
		return answered.fallback;
	const renderBlock = (
		block: AskFormBlock,
		key: number,
		titled: { name: string; title: readonly RichNode[] } | null,
	): ReactNode => {
		if (block.kind === "field") {
			const { field } = block;
			return (
				<RecordField
					key={key}
					field={field}
					index={doc.fields.indexOf(field) + 1}
					title={titled?.name === field.name ? titled.title : field.label}
					receipt={answered?.receipts.get(field.name)}
				/>
			);
		}
		if (block.kind === "details")
			return (
				<AskDetails key={key} open={block.open} summary={block.summary}>
					{block.blocks.map((b, i) => renderBlock(b, i, null))}
				</AskDetails>
			);
		return <StaticBlock key={key} block={block} />;
	};
	return (
		<AskScope
			threadId={threadId}
			toolCallId={toolCallId}
			text={html}
			openArtifact={openArtifact}
		>
			<div className="tv-ask-form" data-testid="ask-record">
				{doc.sections.map((sec, i) => {
					const solo = soloField(sec.blocks);
					const titled =
						solo && sec.title.length > 0
							? { name: solo.name, title: sec.title }
							: null;
					return (
						// biome-ignore lint/suspicious/noArrayIndexKey: 表单分节无 id
						<section key={i} className="flex min-w-0 flex-col gap-2">
							{sec.title.length > 0 && !titled && (
								<div className="tv-ask-qtext">
									<RichContent nodes={sec.title} />
								</div>
							)}
							{sec.blocks.map((b, n) => renderBlock(b, n, titled))}
						</section>
					);
				})}
			</div>
		</AskScope>
	);
}

/** 分节里唯一的、没有自己题干的题：分节标题就是它的题干。 */
export function soloField(
	blocks: readonly AskFormBlock[],
): AskFormField | null {
	const fields = blocks.filter((b) => b.kind === "field");
	const only = fields.length === 1 ? fields[0] : undefined;
	return only && only.field.label.length === 0 ? only.field : null;
}
