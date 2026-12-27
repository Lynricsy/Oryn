/**
 * 内嵌引用（M51）共用的两种形态：句中的药丸与独占一段的卡片。
 * 药丸与输入框占位 / 用户气泡里的原子同款（`lib/token-style`：色调文字 + 加粗，没有底色与边框），图标可以是
 * Nerd Font 字形（文件、Core 地址、原子）或 Phosphor 图标（控制面对象）。卡片是一行：图标块、标题与说明、右侧动作。
 * 不可用的引用：标签加删除线、整体变淡，悬停说明「不可用」。
 */
import type { ReactNode } from "react";
import { Link } from "react-router";
import {
	type TokenCategory,
	type TokenKind,
	tokenPillClass,
	tokenTone,
} from "../../lib/token-style";
import { Icon, type IconName } from "../ui/icons";

export type RefGlyph = { glyph: string } | { icon: IconName };

function Glyph({ g, size }: { g: RefGlyph; size: number }): ReactNode {
	return "glyph" in g ? (
		<span aria-hidden className="select-none">
			{g.glyph}
		</span>
	) : (
		<Icon name={g.icon} size={size} className="shrink-0 self-center" />
	);
}

const PILL =
	"relative inline-flex max-w-full items-baseline gap-[0.3em] align-baseline";

/** 句中的药丸。`to`：站内路由；`href`：新窗口外链；`onOpen`：按钮；都不给时不可点。 */
export function RefPill({
	g,
	label,
	title,
	tone,
	category,
	to,
	href,
	download,
	onOpen,
	unavailable = false,
	opened = false,
	note,
	marker,
}: {
	g: RefGlyph;
	label: string;
	title?: string;
	tone: TokenKind;
	category?: TokenCategory;
	to?: string;
	href?: string;
	download?: string;
	onOpen?(): void;
	unavailable?: boolean;
	/** 正在旁边打开着 */
	opened?: boolean;
	/** 标签后面的一句说明（不加删除线） */
	note?: string;
	/** `data-embed-ref`（种类标记，便于定位） */
	marker?: string;
}): ReactNode {
	const cls = unavailable
		? `${PILL} text-faint opacity-80`
		: `${PILL} ${tokenPillClass(tone, category)}`;
	const body = (
		<>
			<Glyph g={g} size={13} />
			<span
				className={`min-w-0 truncate ${unavailable ? "line-through decoration-1" : ""}`}
			>
				{label}
			</span>
			{note && <span className="shrink-0 text-xs">{note}</span>}
		</>
	);
	const common = { "data-embed-ref": marker, title };
	if (unavailable || (!to && !href && !onOpen))
		return (
			<span {...common} className={cls}>
				{body}
			</span>
		);
	const interactive = `${cls} rounded-sm hover:underline focus-visible:outline-2 focus-visible:outline-[var(--ring)] focus-visible:outline-offset-1`;
	if (to)
		return (
			<Link
				{...common}
				data-opened={opened ? "" : undefined}
				to={to}
				className={`${interactive} data-opened:bg-accent-soft data-opened:ring-2 data-opened:ring-accent-soft`}
			>
				{body}
			</Link>
		);
	if (href)
		return (
			<a
				{...common}
				href={href}
				download={download}
				target={download ? undefined : "_blank"}
				rel="noopener noreferrer"
				className={interactive}
			>
				{body}
			</a>
		);
	return (
		<button
			{...common}
			type="button"
			onClick={onOpen}
			className={`${interactive} cursor-pointer text-left`}
		>
			{body}
		</button>
	);
}

const CARD =
	"md-ref-card flex w-full max-w-md min-w-0 items-center gap-3 rounded-lg border border-border bg-panel px-3 py-2 text-left";

/**
 * 独占一段的卡片：图标块 + 标题（截断）+ 说明（淡色）+ 右侧 `aside`。给了 `to` 时整张卡是站内链接（此时不放动作按钮），
 * 否则是静态块，动作在 `actions` 里。
 */
export function RefCard({
	g,
	title,
	detail,
	hint,
	tone,
	category,
	to,
	aside,
	actions,
	unavailable = false,
	opened = false,
	marker,
}: {
	g: RefGlyph;
	title: ReactNode;
	detail?: ReactNode;
	/** 悬停提示（完整路径 / 地址） */
	hint?: string;
	tone: TokenKind;
	category?: TokenCategory;
	to?: string;
	aside?: ReactNode;
	actions?: ReactNode;
	unavailable?: boolean;
	/** 正在旁边打开着 */
	opened?: boolean;
	marker?: string;
}): ReactNode {
	const body = (
		<>
			<span
				className={`grid size-8 shrink-0 place-items-center rounded-md ${unavailable ? "bg-inset text-faint" : `${tokenTone(tone, category).bg} ${tokenTone(tone, category).glyph}`} text-[15px]`}
			>
				<Glyph g={g} size={16} />
			</span>
			<span className="flex min-w-0 flex-1 flex-col">
				<span
					className={`truncate font-medium text-sm ${unavailable ? "text-faint line-through" : "text-fg"}`}
				>
					{title}
				</span>
				{detail && (
					<span className="truncate text-muted text-xs">{detail}</span>
				)}
			</span>
			{aside}
			{actions && <span className="flex shrink-0 gap-1">{actions}</span>}
		</>
	);
	if (to && !unavailable)
		return (
			<Link
				data-embed-ref={marker}
				data-lightbox-skip=""
				data-opened={opened ? "" : undefined}
				to={to}
				title={hint}
				className={`${CARD} transition-colors duration-150 hover:border-border-strong hover:bg-hover focus-visible:outline-2 focus-visible:outline-[var(--ring)] focus-visible:outline-offset-2 data-opened:border-accent/55 data-opened:bg-accent-soft/60`}
			>
				{body}
			</Link>
		);
	return (
		<div
			data-embed-ref={marker}
			data-lightbox-skip=""
			title={hint}
			className={CARD}
		>
			{body}
		</div>
	);
}

/** 卡片右侧的小动作按钮（打开、下载）。 */
export const CARD_ACTION =
	"inline-flex h-7 items-center gap-1 rounded-md px-2 text-muted text-xs transition-colors duration-150 hover:bg-hover hover:text-fg focus-visible:outline-2 focus-visible:outline-[var(--ring)]";
