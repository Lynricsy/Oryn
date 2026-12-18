/**
 * 富块的渲染（`lib/markdown/syntax.ts` 产出的 `<div data-directive …>`）：告示、折叠、标签页、分栏、卡片、步骤、数字卡片、树。
 * 块体由 react-markdown 照常渲染成子元素；这里只加外框、标题与交互。标题是第一个子元素（`data-dir-title`）。
 * 标签页、折叠在只读页与打印时同样可用（纯前端状态，不记忆、不同步）；流式中标签页跟随最新写出的那一页，用户点过之后以用户为准。
 */
import {
	Children,
	type ComponentProps,
	isValidElement,
	type ReactElement,
	type ReactNode,
	useId,
	useState,
} from "react";
import { useTranslation } from "react-i18next";
import { Icon, type IconName } from "../ui/icons";

type DivProps = ComponentProps<"div"> & { node?: unknown };

/** react-markdown 交给组件的 `data-*` 属性；没有时 undefined。 */
export function attr(props: object, name: string): string | undefined {
	const v = (props as Record<string, unknown>)[name];
	return typeof v === "string" ? v : undefined;
}

const CALLOUT_ICON: Record<string, IconName> = {
	note: "info",
	tip: "lightbulb",
	important: "megaphone",
	warning: "alert",
	caution: "octagonAlert",
	insight: "sparkle",
};

/** 子元素里的标题（`data-dir-title`）与其余内容。 */
function splitChildren(children: ReactNode): {
	title: ReactNode | null;
	body: ReactNode[];
} {
	const list = Children.toArray(children);
	const first = list.find((c) => !(typeof c === "string" && c.trim() === ""));
	if (
		isValidElement<DivProps>(first) &&
		attr(first.props, "data-dir-title") !== undefined
	)
		return {
			title: first.props.children,
			body: list.filter((c) => c !== first),
		};
	return { title: null, body: list };
}

/** 组的成员元素（组体在语法层已整理成只有成员）。 */
function members(children: ReactNode): ReactElement<DivProps>[] {
	return Children.toArray(children).filter(
		(c): c is ReactElement<DivProps> =>
			isValidElement<DivProps>(c) &&
			attr(c.props, "data-directive") !== undefined,
	);
}

/** 渲染 `div`：有 `data-directive` 时是富块，否则照常（标题、`md-solo` 等）。 */
export function MdDiv(props: DivProps): ReactNode {
	const name = attr(props, "data-directive");
	const { node: _node, children, ...rest } = props;
	if (name === undefined) return <div {...rest}>{children}</div>;
	const kind = attr(props, "data-kind") ?? "";
	const unclosed = attr(props, "data-unclosed") !== undefined;
	switch (kind) {
		case "callout":
			return <Callout name={name}>{children}</Callout>;
		case "fold":
			return <Fold>{children}</Fold>;
		case "tabs":
			return <Tabs live={unclosed}>{children}</Tabs>;
		case "columns":
		case "cards":
			return <Grid kind={kind}>{children}</Grid>;
		// 组体里的成员由组渲染；组外的单个成员在语法层已结成隐式组，到不了这里
		case "tab":
		case "column":
		case "card":
			return <Panel kind={kind}>{children}</Panel>;
		default:
			return <ListBlock kind={kind}>{children}</ListBlock>;
	}
}

/** 步骤、数字卡片与树：体内的列表由语法层标好，这里只加标题。 */
function ListBlock({
	kind,
	children,
}: {
	kind: string;
	children: ReactNode;
}): ReactNode {
	const { title, body } = splitChildren(children);
	return (
		<div className={`md-dir md-${kind}`} data-directive={kind}>
			{title !== null && <div className="md-dir-title">{title}</div>}
			{body}
		</div>
	);
}

function Callout({
	name,
	children,
}: {
	name: string;
	children: ReactNode;
}): ReactNode {
	const { t } = useTranslation();
	const { title, body } = splitChildren(children);
	return (
		<aside className="md-dir md-callout" data-directive={name}>
			<div className="md-callout-head">
				<Icon name={CALLOUT_ICON[name] ?? "info"} size={15} aria-hidden />
				<span>{title ?? t(`markdown.${name}`, { defaultValue: name })}</span>
			</div>
			{body.length > 0 && <div className="md-dir-body">{body}</div>}
		</aside>
	);
}

function Fold({ children }: { children: ReactNode }): ReactNode {
	const { t } = useTranslation();
	const { title, body } = splitChildren(children);
	return (
		<details className="md-dir md-fold">
			<summary>
				<Icon
					name="chevronRight"
					size={13}
					aria-hidden
					className="md-fold-chevron"
				/>
				<span>{title ?? t("markdown.details")}</span>
			</summary>
			<div className="md-dir-body">{body}</div>
		</details>
	);
}

/** 标签页：键盘左右键切换（WAI-ARIA tabs）；打印时全部平铺。 */
function Tabs({
	live,
	children,
}: {
	live: boolean;
	children: ReactNode;
}): ReactNode {
	const { t } = useTranslation();
	const id = useId();
	const panels = members(children);
	const [picked, setPicked] = useState<number | null>(null);
	if (panels.length === 0) return <div className="md-dir">{children}</div>;
	// 流式中（组还没闭合）跟随最新的一页，用户点过之后以用户为准
	const active = Math.min(
		picked ?? (live ? panels.length - 1 : 0),
		panels.length - 1,
	);
	const labels = panels.map(
		(p, i) =>
			splitChildren(p.props.children).title ?? t("markdown.tab", { n: i + 1 }),
	);
	const focusTab = (i: number) => {
		setPicked(i);
		document.getElementById(`${id}-t${i}`)?.focus();
	};
	return (
		<div className="md-dir md-tabs" data-directive="tabs">
			<div role="tablist" className="md-tablist">
				{labels.map((label, i) => (
					<button
						// biome-ignore lint/suspicious/noArrayIndexKey: 标签按源码顺序，流式中只在末尾追加
						key={i}
						id={`${id}-t${i}`}
						type="button"
						role="tab"
						aria-selected={i === active}
						aria-controls={`${id}-p${i}`}
						tabIndex={i === active ? 0 : -1}
						className="md-tab"
						onClick={() => setPicked(i)}
						onKeyDown={(e) => {
							if (e.key === "ArrowRight") focusTab((i + 1) % labels.length);
							else if (e.key === "ArrowLeft")
								focusTab((i - 1 + labels.length) % labels.length);
							else if (e.key === "Home") focusTab(0);
							else if (e.key === "End") focusTab(labels.length - 1);
							else return;
							e.preventDefault();
						}}
					>
						{label}
					</button>
				))}
			</div>
			{panels.map((p, i) => (
				<div
					// biome-ignore lint/suspicious/noArrayIndexKey: 同上
					key={i}
					id={`${id}-p${i}`}
					role="tabpanel"
					aria-labelledby={`${id}-t${i}`}
					hidden={i !== active}
					className="md-tabpanel"
				>
					<div className="md-tabpanel-print-label" aria-hidden>
						{labels[i]}
					</div>
					<div className="md-dir-body">
						{splitChildren(p.props.children).body}
					</div>
				</div>
			))}
		</div>
	);
}

function Grid({
	kind,
	children,
}: {
	kind: "columns" | "cards";
	children: ReactNode;
}): ReactNode {
	const panels = members(children);
	if (panels.length === 0) return <div className="md-dir">{children}</div>;
	return (
		<div className={`md-dir md-${kind}`} data-directive={kind}>
			{panels}
		</div>
	);
}

function Panel({
	kind,
	children,
}: {
	kind: "tab" | "column" | "card";
	children: ReactNode;
}): ReactNode {
	const { title, body } = splitChildren(children);
	return (
		<section className={`md-${kind}`}>
			{title !== null && <div className={`md-${kind}-title`}>{title}</div>}
			<div className="md-dir-body">{body}</div>
		</section>
	);
}

type HeadingProps = ComponentProps<"h1"> & { node?: unknown };

/**
 * 文档里带锚点 id 的标题：悬停时左侧露出 `#`，指向本节（锚点由 Markdown 的链接组件在正文内滚动）。
 * `#` 是给鼠标的捷径：不进可访问名、不进 Tab 顺序，读屏照旧按标题导航。脚注区的隐藏标题（`sr-only`）不加。
 */
function heading(Tag: "h1" | "h2" | "h3" | "h4" | "h5" | "h6") {
	return function MdHeading({
		node: _node,
		id,
		className,
		children,
		...rest
	}: HeadingProps): ReactNode {
		const { t } = useTranslation();
		if (!id || className?.includes("sr-only"))
			return (
				<Tag {...rest} id={id} className={className}>
					{children}
				</Tag>
			);
		// 清洗加的 `user-content-` 前缀不进地址（同 GitHub）
		const slug = id.replace(/^user-content-/, "");
		return (
			<Tag {...rest} id={id} className="md-heading">
				{/* biome-ignore lint/a11y/useAnchorContent: 鼠标捷径，有意不进标题的可访问名（读屏按标题导航） */}
				<a
					className="md-anchor"
					href={`#${slug}`}
					title={t("markdown.anchor")}
					aria-hidden
					tabIndex={-1}
				>
					#
				</a>
				{children}
			</Tag>
		);
	};
}

export const HEADINGS = {
	h1: heading("h1"),
	h2: heading("h2"),
	h3: heading("h3"),
	h4: heading("h4"),
	h5: heading("h5"),
	h6: heading("h6"),
};

/** 行内标签 `[INFERENCE]`。 */
export function InlineTag({ name }: { name: string }): ReactNode {
	const { t } = useTranslation();
	return (
		<span
			className="md-tag"
			data-tag={name}
			title={t("markdown.inferenceHint")}
		>
			{t(`markdown.${name}`, { defaultValue: name })}
		</span>
	);
}
