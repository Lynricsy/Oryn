/**
 * 用户气泡正文：轻量 Markdown（切分见 `lib/user-markdown`）。每个字符都原样显示，语法记号只是变淡，
 * 便于核对输入、选中复制得到的就是原文；只有粗体、代码、引用、链接等的样式与纯文本不同。
 * 真实消息与「发送中」的待发任务共用，到达时不跳。
 *
 * 输入区展开出来的原子（`lib/user-tokens`）不按原文显示，而是与输入框占位同款的药丸（`ui/TokenPill`，配色 `lib/token-style`）：
 * 密钥 `@s:<id>` 是 🔑 + 编号或名字（值从不在消息里）、`[Image #n]` / `[Attachment #n: 名字]` 与各类提及是图标 + 短标签
 * （PR / issue 可点开 GitHub，悬停看完整地址 / 路径）、`<ATT id="N">` 块是可折叠卡片。
 * 为了不破坏「选中复制得到原文」，图标与短标签不可选中（`select-none`），原文另放一层透明、可选中的文字叠在上面：
 * 浏览器复制选区时跳过前者、带上后者，拿到的仍是原文。整条正文过长时折叠（同 agent 消息正文的 `Foldable`）。
 * 同仓库的 PR / issue 只写 `#N`：仓库来自 `TokenRepoContext`（转录按线程的项目提供）。
 */
import { type ReactNode, useContext, useMemo, useState } from "react";
import { useTranslation } from "react-i18next";
import { GLYPH } from "../../lib/composer-glyphs";
import { type UserMdStyle, userMarkdown } from "../../lib/user-markdown";
import {
	splitAttBlocks,
	type UserToken,
	type UserTokenHints,
	userTokens,
} from "../../lib/user-tokens";
import { Icon } from "../ui/icons";
import { COPY_LAYER, TokenPill } from "../ui/TokenPill";
import { Foldable } from "./Foldable";
import { TokenRepoContext } from "./token-repo";

/** 用户气泡正文排版：保留原文的空白与换行。 */
const USER_BUBBLE_TEXT =
	"whitespace-pre-wrap break-words text-[0.875rem] leading-[1.375rem]";
/** 低于这两个量的正文排不满折叠高度，不套 `Foldable`。 */
const FOLD_MIN_LINES = 12;
const FOLD_MIN_CHARS = 600;

/** 片段样式；颜色只取一个（Tailwind 同类工具类按样式表先后生效，不能叠）：记号 > 链接 > 引用。 */
function segmentClass(s: UserMdStyle): string {
	const c: string[] = [];
	if (s.block) c.push("font-mono text-[0.86em]");
	if (s.code) c.push("bg-inset font-mono text-[0.9em]");
	if (s.heading || s.strong) c.push("font-semibold");
	if (s.em) c.push("italic");
	if (s.del) c.push("line-through");
	if (s.link) c.push("underline decoration-accent/40 underline-offset-2");
	if (s.marker) c.push("text-faint");
	else if (s.link) c.push("text-accent");
	else if (s.quote) c.push("text-muted");
	return c.join(" ");
}

function TokenChip({ token }: { token: UserToken }): ReactNode {
	const { t } = useTranslation();
	const secret = token.kind === "secret";
	return (
		<TokenPill
			token={token.kind}
			kind={token.tone}
			category={token.category}
			glyph={token.glyph}
			label={token.label || t("transcript.chip.secret")}
			title={secret ? t("transcript.chip.secretTitle") : token.title}
			href={token.href}
			raw={token.raw}
		/>
	);
}

/** 一段正文：Markdown 片段按原子范围切开，原子范围里的字符换成一个 chip。 */
function InlineText({
	text,
	hints,
}: {
	text: string;
	hints?: UserTokenHints;
}): ReactNode {
	const repo = useContext(TokenRepoContext);
	const pieces = useMemo(() => {
		const segments = userMarkdown(text);
		const tokens = userTokens(text, hints, repo);
		const out: ReactNode[] = [];
		let at = 0;
		let ti = 0;
		for (const seg of segments) {
			const end = at + seg.text.length;
			let pos = at;
			while (pos < end) {
				const tok = tokens[ti];
				if (tok && tok.to <= pos) {
					ti++;
					continue;
				}
				if (tok && tok.from <= pos) {
					// 原子从这里开始：画 chip；跨片段延续的部分（起点在前面的片段里）只跳过
					if (tok.from === pos)
						out.push(<TokenChip key={`t${tok.from}`} token={tok} />);
					pos = Math.min(end, tok.to);
					continue;
				}
				const stop = tok ? Math.min(end, tok.from) : end;
				const part = text.slice(pos, stop);
				const cls = segmentClass(seg.style);
				out.push(
					seg.href ? (
						<a
							key={`s${pos}`}
							href={seg.href}
							target="_blank"
							rel="noopener noreferrer"
							className={cls}
						>
							{part}
						</a>
					) : cls ? (
						<span key={`s${pos}`} className={cls}>
							{part}
						</span>
					) : (
						part
					),
				);
				pos = stop;
			}
			at = end;
		}
		return out;
	}, [text, hints, repo]);
	return <>{pieces}</>;
}

/** 包成块的粘贴：卡片头是与输入框占位同款的药丸（粘贴图标 + `#N · 行数`），点开看原文。 */
function AttCard({
	id,
	body,
	raw,
	hints,
}: {
	id: string;
	body: string;
	raw: string;
	hints?: UserTokenHints;
}): ReactNode {
	const { t } = useTranslation();
	const [open, setOpen] = useState(false);
	const lines = body.split("\n").length;
	return (
		<div
			data-testid="att-card"
			className="relative my-1 overflow-hidden rounded-lg border border-border bg-inset/60"
		>
			<button
				type="button"
				aria-expanded={open}
				onClick={() => setOpen(!open)}
				className="flex w-full select-none items-center gap-1.5 whitespace-nowrap px-1.5 py-1 text-left text-muted text-xs transition-colors duration-150 hover:bg-hover hover:text-fg"
			>
				<TokenPill
					kind="paste"
					glyph={GLYPH.paste}
					label={`#${id} · ${t("transcript.chip.lines", { count: lines })}`}
				/>
				<Icon
					name={open ? "chevronUp" : "chevronDown"}
					size={12}
					className="ml-auto"
					aria-hidden
				/>
			</button>
			{open ? (
				<>
					<span aria-hidden data-raw className={COPY_LAYER}>
						{`<ATT id="${id}">\n`}
					</span>
					<div
						data-testid="att-body"
						className="border-border border-t px-2 py-1.5"
					>
						<InlineText text={body} hints={hints} />
					</div>
					<span aria-hidden data-raw className={COPY_LAYER}>
						{"\n</ATT>"}
					</span>
				</>
			) : (
				<span aria-hidden data-raw className={COPY_LAYER}>
					{raw}
				</span>
			)}
		</div>
	);
}

export function UserText({
	text,
	hints,
}: {
	text: string;
	/** Core `richText` 给的显示信息（见 `userSource`）；待发消息与房间消息没有 */
	hints?: UserTokenHints;
}): ReactNode {
	const blocks = useMemo(() => splitAttBlocks(text), [text]);
	const lines = text.split("\n").length;
	const body = (
		<div className={USER_BUBBLE_TEXT}>
			{blocks.map((b, i) =>
				b.kind === "att" ? (
					<AttCard
						// biome-ignore lint/suspicious/noArrayIndexKey: 块由原文切出，顺序即身份
						key={i}
						id={b.id}
						body={b.body}
						raw={b.raw}
						hints={hints}
					/>
				) : (
					<InlineText
						// biome-ignore lint/suspicious/noArrayIndexKey: 块由原文切出，顺序即身份
						key={i}
						// 卡片是块级元素，自带换行：紧挨卡片的一个换行不再显示
						text={trimAround(b.text, blocks[i - 1], blocks[i + 1])}
						hints={hints}
					/>
				),
			)}
		</div>
	);
	// 只有可能超过折叠高度（`max-h-80` ≈ 14 行）的才套 `Foldable`：它挂载时要量一次排版，
	// 每个短气泡都量会让转录逐行强制布局
	return lines > FOLD_MIN_LINES || text.length > FOLD_MIN_CHARS ? (
		<Foldable lines={lines} testId="user-text" toggleClassName="-ml-1.5 pt-1">
			{body}
		</Foldable>
	) : (
		body
	);
}

function trimAround(
	text: string,
	prev: { kind: string } | undefined,
	next: { kind: string } | undefined,
): string {
	let s = text;
	if (prev?.kind === "att" && s.startsWith("\n")) s = s.slice(1);
	if (next?.kind === "att" && s.endsWith("\n")) s = s.slice(0, -1);
	return s;
}
