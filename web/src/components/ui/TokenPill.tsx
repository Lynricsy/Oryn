/**
 * 占位药丸：图标字形 + 短标签，配色与形状取自 `lib/token-style.ts`（与输入框占位同款）。标签里的编号（`#N`）
 * 等宽、加粗，与图标同色。
 * 给了 `raw` 时，原文放在一层透明、可选中的文字里叠在药丸上，图标与标签不可选中：选中复制得到的是原文，不是标签。
 * 给了 `href` 时是新窗口打开的链接（PR / issue 的网页）。
 */
import type { ReactNode } from "react";
import {
	splitTokenNumber,
	TOKEN_NUMBER,
	type TokenCategory,
	type TokenKind,
	tokenPillClass,
	tokenTone,
} from "../../lib/token-style";

/** 标签：编号（`#N`）单独成段，等宽、加粗、用图标色。 */
export function TokenLabel({
	label,
	glyphClass,
	numberClass = TOKEN_NUMBER,
}: {
	label: string;
	glyphClass: string;
	numberClass?: string;
}): ReactNode {
	const parts = splitTokenNumber(label);
	if (!parts) return label;
	const [before, num, after] = parts;
	return (
		<>
			{before}
			<span className={`${numberClass} ${glyphClass}`}>{num}</span>
			{after}
		</>
	);
}

/** 叠在药丸 / 卡片上的原文层：看不见、可选中，复制时还原。 */
export const COPY_LAYER =
	"pointer-events-none absolute inset-0 overflow-hidden whitespace-pre text-transparent";

export function TokenPill({
	kind,
	category,
	glyph,
	label,
	title,
	href,
	raw,
	token,
}: {
	kind: TokenKind;
	category?: TokenCategory;
	glyph: string;
	label: string;
	/** 悬停提示 */
	title?: string;
	href?: string;
	/** 复制时还原的原文 */
	raw?: string;
	/** `data-token`（种类标记，便于定位） */
	token?: string;
}): ReactNode {
	const cls = `relative mx-px inline-flex max-w-full items-baseline gap-1 align-baseline font-medium text-[0.92em] ${tokenPillClass(kind, category)}`;
	const glyphClass = tokenTone(kind, category).glyph;
	const body = (
		<>
			<span aria-hidden className={`select-none ${glyphClass}`}>
				{glyph}
			</span>
			<span className="min-w-0 select-none truncate">
				<TokenLabel label={label} glyphClass={glyphClass} />
			</span>
			{raw !== undefined && (
				<span aria-hidden data-raw className={COPY_LAYER}>
					{raw}
				</span>
			)}
		</>
	);
	return href ? (
		<a
			data-token={token}
			href={href}
			target="_blank"
			rel="noopener noreferrer"
			title={title}
			className={`${cls} hover:underline`}
		>
			{body}
		</a>
	) : (
		<span data-token={token} title={title} className={cls}>
			{body}
		</span>
	);
}
