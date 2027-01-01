/**
 * 等价于 `/(?<!before)head…tail/g` 的逐个匹配，不写正则的向后断言：Safari 16.4（iOS 16.4）以前不认那种写法，
 * 字面量会让整个文件解析失败，页面直接打不开（最低支持 iOS 15，见 docs/plan-m52.md）。
 *
 * 先找 `head`，再看它前面那个字符，都合格才从那里匹配整条规则。被挡下的位置连同紧跟着的一串 `before` 字符一起跳过
 * （它们前面都是 `before`，不可能合格），所以一长串连着的字符也只扫一遍，同向后断言一样不会越来越慢。
 */
export class NotAfter {
	/** 一串连着的 `before` 字符 */
	readonly #run: RegExp;
	readonly #head: RegExp;
	readonly #whole: RegExp;

	/**
	 * @param before 前面不能是的字符：一个字符类，不含 BMP 以外的字符
	 * @param head 规则的开头（可以是先行断言），只用来快速找到候选位置；正则标志以它为准
	 * @param tail 规则的其余部分
	 */
	constructor(before: RegExp, head: RegExp, tail: RegExp) {
		const { flags } = head;
		this.#run = new RegExp(`(?:${before.source})+`, `${flags}y`);
		this.#head = new RegExp(head.source, `${flags}g`);
		this.#whole = new RegExp(
			`(?:${head.source})(?:${tail.source})`,
			`${flags}y`,
		);
	}

	/** 同 `text.matchAll(…)`。 */
	*matchAll(text: string): Generator<RegExpExecArray> {
		for (let at = 0; ; ) {
			this.#head.lastIndex = at;
			const start = this.#head.exec(text)?.index;
			if (start === undefined) return;
			if (start === 0 || this.#runEnd(text, start - 1) === start - 1) {
				this.#whole.lastIndex = start;
				const match = this.#whole.exec(text);
				if (match) {
					yield match;
					at = start + (match[0].length || 1);
					continue;
				}
			}
			at = this.#runEnd(text, start) + 1;
		}
	}

	#runEnd(text: string, from: number): number {
		this.#run.lastIndex = from;
		return this.#run.test(text) ? this.#run.lastIndex : from;
	}
}
