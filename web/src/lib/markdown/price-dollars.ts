/**
 * remark-math 之后再加的一条规则：`$5 和 $10` 是价格，不是公式。单个 `$` 的行内公式两端都要像公式的边界——
 * 前后不紧挨字母数字，内侧不是空白；不满足时这个 `$` 按字面显示，后面的 `$` 照常重新配对。
 * 判定是否加载 KaTeX 的 `MATH_RE`（`components/markdown/schema.ts`）用同样的边界。
 */
import type { Construct, State } from "micromark-util-types";
import type { Processor } from "unified";

const DOLLAR = 36;
const WORD_RE = /\w/;
const INNER_RE = /^\$[^\s$](?:[\s\S]*[^\s\\])?\$$/;

function isWord(code: number | null): boolean {
	return code !== null && code > 0 && WORD_RE.test(String.fromCharCode(code));
}

function strict(math: Construct): Construct {
	return {
		...math,
		tokenize(effects, ok, nok): State {
			const before = this.previous;
			return effects.attempt(
				math,
				(code) => {
					const token = this.events.at(-1)?.[1];
					const raw = token ? this.sliceSerialize(token) : "";
					if (raw.startsWith("$$")) return ok(code);
					return isWord(before) || isWord(code) || !INNER_RE.test(raw)
						? nok(code)
						: ok(code);
				},
				nok,
			);
		},
	};
}

export function remarkPriceDollars(this: Processor): undefined {
	const data = this.data();
	data.micromarkExtensions = data.micromarkExtensions?.map((ext) => {
		const math = ext.text?.[DOLLAR];
		return math && !Array.isArray(math)
			? { ...ext, text: { ...ext.text, [DOLLAR]: strict(math) } }
			: ext;
	});
}
