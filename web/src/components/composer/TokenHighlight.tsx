/**
 * 输入框正文的镜像层：textarea 的文字是透明的（只留光标、选区与 placeholder），正文由这一层画出来——
 * 普通文字用正文色，占位画成 chip：字形按类别上色、标签用正文色、药丸底色与形状来自 `lib/token-style.ts`
 * （与转录里的 chip 同一份）。层放在文本框之下，排版（字体、字号、行高、内边距、换行）与它一致，逐像素对齐；
 * 药丸的内边距用 padding 配等量负 margin 抵消，不改变字宽与换行。滚动位置跟随 `inputRef`，文本框出现滚动条时
 * 右边让出同样宽度。草稿为空时不渲染（placeholder 由文本框自己画）。
 */
import {
	memo,
	type ReactNode,
	type RefObject,
	useLayoutEffect,
	useMemo,
	useRef,
} from "react";
import { findTokens, type TokenTable } from "../../lib/composer-tokens";
import { TOKEN_PILL_SHAPE, tokenTone } from "../../lib/token-style";

export const TokenHighlight = memo(function TokenHighlight({
	text,
	tokens,
	className,
	inputRef,
	disabled = false,
}: {
	text: string;
	tokens: TokenTable;
	className: string;
	inputRef: RefObject<HTMLTextAreaElement | null>;
	/** 文本框禁用时正文变淡（原先由文本框自己的禁用文字色体现，现在文字由本层绘制）。 */
	disabled?: boolean;
}): ReactNode {
	const layerRef = useRef<HTMLDivElement>(null);
	const parts = useMemo(() => {
		const out: ReactNode[] = [];
		let last = 0;
		for (const s of findTokens(text, tokens)) {
			const tok = s.token;
			const tone = tokenTone(
				tok.kind,
				tok.kind === "mention" ? tok.category : undefined,
			);
			const shown = text.slice(s.start, s.end);
			const glyph = String.fromCodePoint(shown.codePointAt(0) ?? 0);
			out.push(
				text.slice(last, s.start),
				<span
					key={s.start}
					data-token-kind={tok.kind}
					className={`${TOKEN_PILL_SHAPE} ${tone.bg} -mx-[3px] box-decoration-clone px-[3px] py-px`}
				>
					<span className={tone.glyph}>{glyph}</span>
					{shown.slice(glyph.length)}
				</span>,
			);
			last = s.end;
		}
		// 末尾的换行在 div 里不占行：补一个零宽字符，与文本框的行数一致
		const tail = text.slice(last);
		out.push(tail.endsWith("\n") ? `${tail}\u200b` : tail);
		return out;
	}, [text, tokens]);
	const shown = text !== "";
	// biome-ignore lint/correctness/useExhaustiveDependencies: 正文变化可能让文本框出现 / 收起滚动条
	useLayoutEffect(() => {
		const input = inputRef.current;
		const layer = layerRef.current;
		if (!shown || !input || !layer) return;
		const sync = () => {
			layer.style.right = `${input.offsetWidth - input.clientWidth}px`;
			layer.scrollTop = input.scrollTop;
		};
		sync();
		input.addEventListener("scroll", sync, { passive: true });
		window.addEventListener("resize", sync);
		return () => {
			input.removeEventListener("scroll", sync);
			window.removeEventListener("resize", sync);
		};
	}, [shown, inputRef, text]);
	if (!shown) return null;
	return (
		<div
			ref={layerRef}
			aria-hidden
			data-testid="composer-mirror"
			className={`pointer-events-none absolute inset-0 overflow-hidden whitespace-pre-wrap break-words text-fg ${disabled ? "opacity-50" : ""} ${className}`}
		>
			{parts}
		</div>
	);
});

/**
 * 配合镜像层的文本框类名：文字透明（由镜像层绘制），光标用正文色，选区用半透明底色让下面的文字仍可读。
 */
export const MIRRORED_INPUT =
	"text-transparent caret-[var(--color-fg)] selection:bg-[color-mix(in_oklab,var(--brand)_28%,transparent)] selection:text-transparent";
