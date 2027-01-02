/**
 * 合着的那一行里，命令、路径、搜索词的淡色。
 * 只按字面切词，不解析语义；切不出来的留原色。颜色在 rail.css 的 --tk-*，比点开后的高亮浅一档。
 */
import { memo, type ReactNode } from "react";

type Rule = readonly [kind: string, re: RegExp];

const PATH =
	/(?:~|\.{1,2})?\/?(?:[\w.@*-]+\/)+[\w.@*-]*|[\w@*-][\w.@*-]*\.(?:tsx?|jsx?|mjs|go|css|md|json|ya?ml|sh|py|rs|kt|swift|html|sql|log|txt|toml|lock)\b/y;
const STRING = /"(?:\\.|[^"\\])*"?|'[^']*'?|`(?:\\.|[^`\\])*`?/y;

const SHELL: readonly Rule[] = [
	["s", STRING],
	["v", /\$\{?\w+\}?|\b[A-Z_]{2,}=/y],
	["o", /&&|\|\|?|;|>>?|<<?|\\$/y],
	["f", /--?[A-Za-z][\w-]*=?/y],
	["p", PATH],
	["n", /\b\d+(?:\.\d+)?\b/y],
	["", /[\w.@:+,~^%-]+|\s+|./y],
];

const CODE: readonly Rule[] = [
	["s", STRING],
	[
		"k",
		/\b(?:const|let|var|await|async|return|for|of|in|if|else|new|import|from|def|class|with|as|not|and|or|print|function|export)\b/y,
	],
	["c", /[A-Za-z_$][\w$]*(?=\()/y],
	["n", /\b\d[\d_.]*\b/y],
	["", /[\w$]+|\s+|./y],
];

/** 搜索词：转义和元字符一种色，字面一种色 */
const QUERY: readonly Rule[] = [
	["o", /\\.|[|()[\]{}^$*+?]/y],
	["s", /[^\\|()[\]{}^$*+?]+/y],
];

/** 报错里最该先看到的那个词 */
const ERROR: readonly Rule[] = [
	[
		"e",
		/\b(?:CONFLICT|FAIL(?:ED)?|[A-Z]\w*Error|error|fatal|panic|denied|rejected|not found|did not match|refused|timed? ?out|expired|Unauthorized|exceeded|ERR_\w+)\b|✗|×/y,
	],
	["p", PATH],
	["", /[\w.@:+,~^%-]+|\s+|./y],
];

const RULES = {
	error: ERROR,
	shell: SHELL,
	code: CODE,
	query: QUERY,
	path: [
		["p", PATH],
		["", /[^\s]+|\s+/y],
	] as readonly Rule[],
};

export const Tint = memo(function Tint({
	text,
	as,
}: {
	text: string;
	as: keyof typeof RULES;
}): ReactNode {
	const out: ReactNode[] = [];
	let at = 0;
	let plain = "";
	// 每段命令的第一个词是程序名
	let head = as === "shell";
	const flush = () => {
		if (plain) out.push(plain);
		plain = "";
	};
	while (at < text.length) {
		let hit = false;
		for (const [rule, re] of RULES[as]) {
			re.lastIndex = at;
			const m = re.exec(text)?.[0];
			if (!m) continue;
			let kind = rule;
			if (as === "shell") {
				if (kind === "o" && /^[&|;]/.test(m)) head = true;
				else if (head && m.trim() && kind !== "v") {
					kind = "c";
					head = false;
				}
			}
			if (kind) {
				flush();
				out.push(
					<i key={at} data-tk={kind}>
						{m}
					</i>,
				);
			} else plain += m;
			at += m.length;
			hit = true;
			break;
		}
		if (!hit) plain += text[at++];
	}
	flush();
	return out;
});
