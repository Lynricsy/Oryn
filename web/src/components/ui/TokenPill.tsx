/**
 * 占位：图标字形 + 短标签，整体染成种类的色调并加粗，没有底色与边框（配色取自 `lib/token-style.ts`，与输入框占位同款）。
 * 给了 `raw` 时，原文放在一层透明、可选中的文字里叠在占位上，图标与标签不可选中：选中复制得到的是原文，不是标签。
 * 给了 `href` 时是新窗口打开的链接（PR / issue 的网页）。
 */
import type { ReactNode } from "react";
import {
	type TokenCategory,
	type TokenKind,
	tokenPillClass,
} from "../../lib/token-style";

/** 叠在占位 / 卡片上的原文层：看不见、可选中，复制时还原。 */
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
	const cls = `relative inline-flex max-w-full items-baseline gap-[0.3em] align-baseline ${tokenPillClass(kind, category)}`;
	const body = (
		<>
			<span aria-hidden className="select-none">
				{glyph}
			</span>
			<span className="min-w-0 select-none truncate">{label}</span>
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
