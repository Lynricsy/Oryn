/**
 * 输入框占位的药丸底色：放在文本框之下、排版与它一致的镜像层（同 `RefHighlight`），字透明，只给占位画底色
 * （配色与转录里的 chip 同一份，见 `lib/token-style.ts`）；字仍由文本框绘制（文本框须是定位元素且排在本层之后）。
 * 滚动位置跟随 `inputRef`。没有占位时不渲染。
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
}: {
	text: string;
	tokens: TokenTable;
	className: string;
	inputRef: RefObject<HTMLTextAreaElement | null>;
}): ReactNode {
	const layerRef = useRef<HTMLDivElement>(null);
	const parts = useMemo(() => {
		const spans = findTokens(text, tokens);
		if (spans.length === 0) return null;
		const out: ReactNode[] = [];
		let last = 0;
		for (const s of spans) {
			const tok = s.token;
			const tone = tokenTone(
				tok.kind,
				tok.kind === "mention" ? tok.category : undefined,
			);
			out.push(
				text.slice(last, s.start),
				<mark
					key={s.start}
					data-token-kind={tok.kind}
					className={`${TOKEN_PILL_SHAPE} ${tone.bg} text-transparent`}
				>
					{text.slice(s.start, s.end)}
				</mark>,
			);
			last = s.end;
		}
		out.push(text.slice(last));
		return out;
	}, [text, tokens]);
	const shown = parts !== null;
	useLayoutEffect(() => {
		const input = inputRef.current;
		const layer = layerRef.current;
		if (!shown || !input || !layer) return;
		const sync = () => {
			layer.scrollTop = input.scrollTop;
		};
		sync();
		input.addEventListener("scroll", sync, { passive: true });
		return () => input.removeEventListener("scroll", sync);
	}, [shown, inputRef]);
	if (!parts) return null;
	return (
		<div
			ref={layerRef}
			aria-hidden
			data-testid="token-highlight"
			className={`pointer-events-none absolute inset-0 overflow-hidden whitespace-pre-wrap break-words text-transparent ${className}`}
		>
			{parts}
		</div>
	);
});
