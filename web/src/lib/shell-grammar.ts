/**
 * highlight.js 的 bash 只认内建命令和关键字，`git`、`gh` 和参数都是一片黑。这里在它的规则上补两类：命令名（一条命令的
 * 第一个词）和参数（`-x`、`--xxx`）。颜色仍是全站的 `--syn-*`，只为好读，不表示安全或危险。
 */
import type { LanguageFn, Mode } from "highlight.js";

/** 不是命令名的：关键字，和 bash 规则自己会上色的内建命令。 */
const RESERVED =
	"(?:if|then|else|elif|fi|for|while|until|in|do|done|case|esac|function|select|time|echo|cd|set|export|test|read|printf|source|exit|return|local|unset|shift|trap|eval|exec|wait|true|false)";
/**
 * 命令开头：行首（不是上一行用 `\` 接下来的）、管道与连接符之后、`do` / `then` / `sudo` 这类词之后。
 * 回看的空白都有上限：不封顶时一大串空格会算得很慢。
 *
 * 这里保留向后断言：交给 highlight.js 拼进一条大正则，没法改成逐个核对。旧 Safari（16.4 以前）不认，所以一律在运行时
 * 拼出来，不写字面量：认不得时只是这一块取不成、命令没有颜色，不会让打进同一个文件的别的代码（文档查看器）也解析不了。
 */
const START = String.raw`(?:(?<=(?:^|[\n;|&(])[ \t]{0,40})(?<!\\\n[ \t]{0,40})|(?<=(?:^|[\s;|&(])(?:if|then|else|elif|do|while|until|sudo|env|exec|time|nohup)[ \t]{1,8}))`;

const NAME: Mode = {
	scope: "title",
	begin: new RegExp(
		String.raw`${START}(?!${RESERVED}(?![\w./-]))[\w.~/][\w.~/+-]*(?![\w=(]|\+=|\[)`,
	),
	relevance: 0,
};
const FLAG: Mode = {
	scope: "type",
	begin: String.raw`(?<=\s)--?[A-Za-z][\w-]*`,
	relevance: 0,
};

export function withNames(bash: LanguageFn): LanguageFn {
	return (hljs) => {
		const lang = bash(hljs);
		return { ...lang, contains: [NAME, FLAG, ...lang.contains] };
	};
}
