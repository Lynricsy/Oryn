/**
 * `:::name 标题` … `:::` 富块的 micromark 构造（流级、容器式）：块体按文档内容递归解析（可以含列表、引用、代码与嵌套块），
 * 闭合规则同 Core `directiveExtent`：关块行关掉最内层冒号数相同的块，没有就关最内层冒号更少的；块体里的开块行（词汇外的名字也算）
 * 入栈，围栏代码里的冒号行是代码。名字不在词汇里时整行照常是段落文字。没有关块行的块延伸到所在容器的末尾。
 *
 * 起点参照 micromark-extension-directive 的容器构造（MIT），标题改为开块行名字之后的整行（Core 的写法），不收 `{属性}`。
 */
import { factorySpace } from "micromark-factory-space";
import {
	asciiAlpha,
	asciiAlphanumeric,
	markdownLineEnding,
	markdownSpace,
} from "micromark-util-character";
import type {
	Code,
	Construct,
	Effects,
	Extension,
	State,
	Token,
	TokenizeContext,
} from "micromark-util-types";
import { BlockNesting, directiveName } from "./vocabulary";

declare module "micromark-util-types" {
	interface TokenTypeMap {
		orynDirective: "orynDirective";
		orynDirectiveFence: "orynDirectiveFence";
		orynDirectiveSequence: "orynDirectiveSequence";
		orynDirectiveName: "orynDirectiveName";
		orynDirectiveTitle: "orynDirectiveTitle";
		orynDirectiveContent: "orynDirectiveContent";
		orynDirectiveClose: "orynDirectiveClose";
	}
}

const COLON = 58;
const DASH = 45;
const LEFT_BRACKET = 91;
const TAB = -2;
const VIRTUAL_SPACE = -1;

const nonLazyLine: Construct = { tokenize: tokenizeNonLazyLine, partial: true };

const directive: Construct = {
	name: "orynDirective",
	tokenize: tokenizeDirective,
	concrete: true,
};

/** micromark 语法扩展：`:` 开头的流级块。 */
export function directiveSyntax(): Extension {
	return { flow: { [COLON]: [directive] } };
}

function tokenizeDirective(
	this: TokenizeContext,
	effects: Effects,
	ok: State,
	nok: State,
): State {
	const self = this;
	const tail = self.events[self.events.length - 1];
	const initialSize =
		tail && tail[1].type === "linePrefix"
			? tail[2].sliceSerialize(tail[1], true).length
			: 0;
	let colons = 0;
	let name = "";
	let nesting = new BlockNesting(3);
	let line = "";
	let previous: Token | undefined;
	const closing: Construct = { tokenize: tokenizeClosing, partial: true };
	return start;

	function start(code: Code): State | undefined {
		effects.enter("orynDirective");
		effects.enter("orynDirectiveFence");
		effects.enter("orynDirectiveSequence");
		return sequenceOpen(code);
	}

	function sequenceOpen(code: Code): State | undefined {
		if (code === COLON) {
			effects.consume(code);
			colons++;
			return sequenceOpen;
		}
		if (colons < 3) return nok(code);
		effects.exit("orynDirectiveSequence");
		return markdownSpace(code)
			? factorySpace(effects, nameStart, "whitespace")(code)
			: nameStart(code);
	}

	function nameStart(code: Code): State | undefined {
		if (!asciiAlpha(code)) return nok(code);
		effects.enter("orynDirectiveName");
		return nameInside(code);
	}

	function nameInside(code: Code): State | undefined {
		if (code !== null && (asciiAlphanumeric(code) || code === DASH)) {
			name += String.fromCharCode(code);
			effects.consume(code);
			return nameInside;
		}
		effects.exit("orynDirectiveName");
		const boundary =
			code === null ||
			markdownLineEnding(code) ||
			markdownSpace(code) ||
			code === LEFT_BRACKET;
		if (!boundary || !directiveName(name)) return nok(code);
		nesting = new BlockNesting(colons);
		return markdownSpace(code)
			? factorySpace(effects, titleStart, "whitespace")(code)
			: titleStart(code);
	}

	function titleStart(code: Code): State | undefined {
		if (code === null || markdownLineEnding(code)) return openAfter(code);
		effects.enter("orynDirectiveTitle");
		effects.enter("chunkText", {
			contentType: "text",
			_contentTypeTextTrailing: true,
		});
		return title(code);
	}

	function title(code: Code): State | undefined {
		if (code === null || markdownLineEnding(code)) {
			effects.exit("chunkText");
			effects.exit("orynDirectiveTitle");
			return openAfter(code);
		}
		effects.consume(code);
		return title;
	}

	function openAfter(code: Code): State | undefined {
		effects.exit("orynDirectiveFence");
		if (code === null) return after(code);
		// 打断段落时只需确认开块行成立
		if (self.interrupt) return ok(code);
		return effects.attempt(nonLazyLine, contentStart, after)(code);
	}

	function contentStart(code: Code): State | undefined {
		if (code === null) return after(code);
		if (markdownLineEnding(code))
			return effects.check(nonLazyLine, emptyContentAfter, after)(code);
		effects.enter("orynDirectiveContent");
		return lineStart(code);
	}

	function emptyContentAfter(code: Code): State | undefined {
		effects.enter("orynDirectiveContent");
		return lineStart(code);
	}

	function lineStart(code: Code): State | undefined {
		return effects.attempt(
			closing,
			afterContent,
			initialSize
				? factorySpace(effects, chunkStart, "linePrefix", initialSize + 1)
				: chunkStart,
		)(code);
	}

	function chunkStart(code: Code): State | undefined {
		if (code === null) return afterContent(code);
		if (markdownLineEnding(code))
			return effects.check(nonLazyLine, chunkNonLazyStart, afterContent)(code);
		return chunkNonLazyStart(code);
	}

	function chunkNonLazyStart(code: Code): State | undefined {
		const token = effects.enter("chunkDocument", {
			contentType: "document",
			previous,
		});
		if (previous) previous.next = token;
		previous = token;
		line = "";
		return contentContinue(code);
	}

	function contentContinue(code: Code): State | undefined {
		if (code === null) {
			const t = effects.exit("chunkDocument");
			self.parser.lazy[t.start.line] = false;
			return afterContent(code);
		}
		if (markdownLineEnding(code)) {
			nesting.advance(line);
			line = "";
			return effects.check(nonLazyLine, nonLazyLineAfter, lineAfter)(code);
		}
		if (code === TAB) line += "\t";
		else if (code !== VIRTUAL_SPACE) line += String.fromCharCode(code);
		effects.consume(code);
		return contentContinue;
	}

	function nonLazyLineAfter(code: Code): State | undefined {
		effects.consume(code);
		const t = effects.exit("chunkDocument");
		self.parser.lazy[t.start.line] = false;
		return lineStart;
	}

	function lineAfter(code: Code): State | undefined {
		const t = effects.exit("chunkDocument");
		self.parser.lazy[t.start.line] = false;
		return afterContent(code);
	}

	function afterContent(code: Code): State | undefined {
		effects.exit("orynDirectiveContent");
		return after(code);
	}

	function after(code: Code): State | undefined {
		effects.exit("orynDirective");
		return ok(code);
	}

	function tokenizeClosing(
		this: TokenizeContext,
		effects: Effects,
		ok: State,
		nok: State,
	): State {
		let size = 0;
		return factorySpace(effects, prefixAfter, "linePrefix", 4);

		function prefixAfter(code: Code): State | undefined {
			if (code !== COLON) return nok(code);
			effects.enter("orynDirectiveClose");
			effects.enter("orynDirectiveSequence");
			return sequence(code);
		}

		function sequence(code: Code): State | undefined {
			if (code === COLON) {
				effects.consume(code);
				size++;
				return sequence;
			}
			if (size < 3 || !nesting.canClose(size)) return nok(code);
			effects.exit("orynDirectiveSequence");
			return factorySpace(effects, end, "whitespace")(code);
		}

		function end(code: Code): State | undefined {
			if (code !== null && !markdownLineEnding(code)) return nok(code);
			effects.exit("orynDirectiveClose");
			return ok(code);
		}
	}
}

function tokenizeNonLazyLine(
	this: TokenizeContext,
	effects: Effects,
	ok: State,
	nok: State,
): State {
	const self = this;
	return start;

	function start(code: Code): State | undefined {
		effects.enter("lineEnding");
		effects.consume(code);
		effects.exit("lineEnding");
		return lineStart;
	}

	function lineStart(code: Code): State | undefined {
		return self.parser.lazy[self.now().line] ? nok(code) : ok(code);
	}
}
