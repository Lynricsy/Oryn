/**
 * 一条命令怎么排：哪几行是 shell、哪几行是夹在里面的别的语言，折行时哪些字不拆开。
 * 只加标签，不加字符：复制出来和原文一字不差。
 */

export interface ShellSegment {
	text: string;
	/** 按 shell 高亮；false = 照纯文本显示 */
	shell: boolean;
}

/** 连着的 `<` 整串取下来，正好两个才算：不用向后断言，旧 Safari 一见到就整个文件不认。 */
const HEREDOC = /(<+)(-?)[ \t]*(?:'([^'\n]+)'|"([^"\n]+)"|\\?([\w.-]+))/g;

/**
 * `<<'E'` 下一行到结束标记（含）是别的语言，不按 shell 上色。各段首尾相接就是原文。
 * 找不到结束标记的（移位运算、写在引号里的 `<<`）仍当 shell。
 */
export function shellSegments(command: string): ShellSegment[] {
	if (!command.includes("<<")) return [{ text: command, shell: true }];
	const lines = command.split("\n");
	const out: ShellSegment[] = [];
	let from = 0;
	const push = (to: number, shell: boolean) => {
		if (to > from)
			out.push({
				text: `${lines.slice(from, to).join("\n")}${to < lines.length ? "\n" : ""}`,
				shell,
			});
		from = Math.max(from, to);
	};
	for (let i = 0; i < lines.length; i++) {
		let at = i + 1;
		for (const m of (lines[i] ?? "").matchAll(HEREDOC)) {
			if (m[1]?.length !== 2) continue;
			const word = m[3] ?? m[4] ?? m[5];
			const end = lines.findIndex(
				(l, k) => k >= at && (m[2] ? l.replace(/^\t+/, "") : l) === word,
			);
			if (end < 0) continue;
			push(at, true);
			push(end + 1, false);
			at = end + 1;
		}
		i = at - 1;
	}
	push(lines.length, true);
	return out;
}

/** 只要前 `length` 个字。先按整条命令分段再截，截在别的语言中间也不会被当成 shell。 */
export function clipSegments(
	segments: readonly ShellSegment[],
	length: number,
): ShellSegment[] {
	const out: ShellSegment[] = [];
	let left = length;
	for (const s of segments) {
		if (left <= 0) break;
		out.push(s.text.length > left ? { ...s, text: s.text.slice(0, left) } : s);
		left -= s.text.length;
	}
	return out;
}

const ESCAPES: Record<string, string> = {
	"&": "&amp;",
	"<": "&lt;",
	">": "&gt;",
	'"': "&quot;",
	"'": "&#x27;",
};

export function escapeHtml(text: string): string {
	return text.replace(/[&<>"']/g, (c) => ESCAPES[c] ?? c);
}

const TOKEN = /<\/?span[^>]*>|&(?:#x?[\da-f]+|[a-z]+);|[\s\S]/gi;
/** 连着的可见 ASCII；中文本来就能在字间断，不算进来 */
const RUN = /[!-~]+/g;

/**
 * 把一行（`text` 与它转义或高亮过的 `html`）里会被拆开的块包成 `.cmd-word`：只在空格处断，`--delete`、`origin/main` 整块
 * 换行，比一行还长的才从中间断。纯字母的词浏览器本来就不拆，不包。高亮的标签可以跨块。
 */
export function keepWords(text: string, html: string): string {
	const lead = text.search(/\S/);
	const words = new Map<number, number>();
	for (const m of text.matchAll(RUN))
		if (/\W/.test(m[0]) && m[0].length > 1)
			words.set(m.index, m.index + m[0].length);
	if (words.size === 0) return html;
	const open: string[] = [];
	const shut = () => "</span>".repeat(open.length);
	let out = "";
	let pos = 0;
	let end = -1;
	for (const [tok] of html.matchAll(TOKEN)) {
		if (tok.length > 1 && tok.startsWith("<")) {
			if (tok === "</span>") open.pop();
			else open.push(tok);
			out += tok;
			continue;
		}
		const to = words.get(pos);
		if (to !== undefined) {
			end = to;
			// 打头的那块太长、要从中间断时，断下来的也往里缩
			out += `${shut()}<span class="${pos === lead ? "cmd-word cmd-word-head" : "cmd-word"}">${open.join("")}`;
		}
		out += tok;
		pos++;
		if (pos === end) out += `${shut()}</span>${open.join("")}`;
	}
	// 颜色正好在块边上开始或结束时会留下空标签
	return out.replace(/<span[^>]*><\/span>/g, "");
}

/** 这一行自己缩进了几格（制表符按 4 格）。太深的按 12 格算，窄屏上折下来的部分还要有地方写。 */
export function indentOf(line: string): number {
	let n = 0;
	for (const c of line) {
		if (c === "\t") n += 4 - (n % 4);
		else if (c === " ") n++;
		else break;
	}
	return Math.min(n, 12);
}
