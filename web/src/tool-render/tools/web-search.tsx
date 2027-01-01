/**
 * `web_search` — 由搜索提供方（或带搜索的模型）完成的网页搜索。结果形状见 oryn-core `web/search/`：
 * `details.response` 带综合答案 `answer`、来源 `sources`（标题、地址、摘要、时效、作者）、引用 `citations`、
 * 相关问题、模型实际搜过的查询、用量与提供方；回退时 `details.failures` 列出失败的提供方。
 *
 * 提供方分两类，版式随之不同：
 * - 给综合答案的（exa、perplexity、带搜索的模型等）：先是 Markdown 渲染的答案（原样，不按位置给 `[n]` 补链接：
 *   Core 会按查询约束单独过滤 `sources`，答案里的编号未必还对得上），再是带序号的紧凑来源卡片网格；
 * - 只给结果列表的（brave、duckduckgo、google、searxng 等）：来源就是正文，排成搜索结果页式的列表：
 *   站点标记 + 主机 › 路径 + 时效，标题，摘要（查询词加粗）。
 * 两种都只先显示前几条，其余点开再看；之后是引用、相关问题与实际搜过的查询，最末一行灰字给出提供方与用量。
 * 头部读数是来源的站点标记 + 来源数；搜索中头部写「搜索中」，展开体是骨架行。
 * 结果文本（给模型看的、末尾附来源清单的纯文本）只在没有结构化 details 时才渲染。
 */
import { type ReactNode, useState } from "react";
import { useTranslation } from "react-i18next";
import { Icon } from "../../components/ui/icons";
import { formatRelative, formatTokens } from "../../lib/format";
import { Badge, InvalidArg, MarkdownBlock, Note, SiteMark } from "../parts";
import type { ToolRenderer, ToolRenderProps } from "../types";
import {
	crumbsOf,
	detailsRecord,
	hostOf,
	isRecord,
	normalizeWs,
	num,
	resultTextOf,
	str,
	truncate,
} from "../util";

interface Source {
	url: string;
	title: string;
	host: string;
	snippet: string;
	age: string;
	author: string;
}

interface Citation {
	url: string;
	title: string;
	text: string;
}

interface SearchView {
	answer: string;
	sources: Source[];
	citations: Citation[];
	related: string[];
	queries: string[];
	provider: string;
	model: string;
	authMode: string;
	usage: {
		input: number | null;
		output: number | null;
		total: number | null;
		searches: number | null;
	};
	failures: { provider: string; reason: string }[];
	error: string;
}

const RECENCY = ["day", "week", "month", "year"] as const;

/** 先显示的条数：结果列表 / 答案下的来源卡片。 */
const LIST_LIMIT = 5;
const GRID_LIMIT = 6;

function strings(value: unknown): string[] {
	return Array.isArray(value)
		? value.filter((v): v is string => typeof v === "string" && v.trim() !== "")
		: [];
}

/** 与 `termsPattern` 里不含其它文字的词对应：这类词只从词首匹配 */
const LATIN_TERM_RE = /^[\p{Script=Latin}\p{N}_-]+$/iu;
const WORD_CHAR_RE = /^[\p{Script=Latin}\p{N}]$/iu;
const WORD_TAIL_RE = /[\p{Script=Latin}\p{N}]*/iuy;

/**
 * 摘要里要加粗的查询词：输入查询与实际搜过的查询按空白拆开，去掉引号、`site:` 一类指令、
 * `-排除词` 与 OR/AND，至少两个字符；按长度从长到短，长词先匹配。没有可用的词时返回 null。
 * 这里只找词本身出现的位置，词首与词尾由 `termHits` 处理。
 */
function termsPattern(queries: readonly string[]): RegExp | null {
	const seen = new Set<string>();
	for (const q of queries) {
		for (const raw of q.split(/\s+/)) {
			const word = raw.replace(/^["'“”(]+|["'“”),.;!?]+$/gu, "");
			if (
				[...word].length < 2 ||
				word.includes(":") ||
				word.startsWith("-") ||
				word === "OR" ||
				word === "AND"
			)
				continue;
			seen.add(word.toLowerCase());
		}
	}
	if (seen.size === 0) return null;
	const words = [...seen]
		.sort((a, b) => b.length - a.length)
		.slice(0, 12)
		.map((w) => w.replace(/[.*+?^${}()|[\]\\]/g, "\\$&"));
	return new RegExp(words.join("|"), "giu");
}

/**
 * 命中的区间。拉丁字母的词只从词首匹配、并加粗到词尾（`resume` 命中整个 `resumed`，不命中 `presume`）；
 * 中日韩等不以空格分词的文字按子串匹配。
 */
function* termHits(
	text: string,
	pattern: RegExp,
): Generator<[start: number, end: number]> {
	pattern.lastIndex = 0;
	for (let m = pattern.exec(text); m; m = pattern.exec(text)) {
		const start = m.index;
		if (LATIN_TERM_RE.test(m[0])) {
			const before = [...text.slice(Math.max(0, start - 2), start)].pop();
			if (before !== undefined && WORD_CHAR_RE.test(before)) {
				// 词中间的不算，从下一个字接着找
				pattern.lastIndex =
					start + ((text.codePointAt(start) ?? 0) > 0xffff ? 2 : 1);
				continue;
			}
			WORD_TAIL_RE.lastIndex = pattern.lastIndex;
			WORD_TAIL_RE.test(text);
			pattern.lastIndex = WORD_TAIL_RE.lastIndex;
		}
		yield [start, pattern.lastIndex];
	}
}

/** 摘要按查询词切段，命中的段加粗。 */
function highlighted(text: string, pattern: RegExp | null): ReactNode {
	if (!pattern) return text;
	const parts: ReactNode[] = [];
	let last = 0;
	for (const [start, end] of termHits(text, pattern)) {
		parts.push(
			text.slice(last, start),
			<b key={start} className="tv-ws-hit">
				{text.slice(start, end)}
			</b>,
		);
		last = end;
	}
	parts.push(text.slice(last));
	return parts;
}

/** 来源的时效：`ageSeconds` 按界面语言写成相对时间，否则原样用 `publishedDate`。 */
function ageOf(source: Record<string, unknown>): string {
	const seconds = num(source.ageSeconds);
	if (seconds !== null && seconds >= 0)
		return formatRelative(Date.now() - seconds * 1000);
	return str(source.publishedDate) ?? "";
}

function viewOf(details: Record<string, unknown> | null): SearchView | null {
	const response =
		details && isRecord(details.response) ? details.response : null;
	if (!details || !response) return null;
	const sources: Source[] = [];
	if (Array.isArray(response.sources)) {
		for (const s of response.sources) {
			if (!isRecord(s)) continue;
			const url = str(s.url) ?? "";
			sources.push({
				url,
				title: normalizeWs(str(s.title) ?? ""),
				host: hostOf(url),
				snippet: normalizeWs(str(s.snippet) ?? ""),
				age: ageOf(s),
				author: str(s.author) ?? "",
			});
		}
	}
	const citations: Citation[] = [];
	if (Array.isArray(response.citations)) {
		for (const c of response.citations) {
			if (!isRecord(c)) continue;
			const url = str(c.url) ?? "";
			if (!url) continue;
			citations.push({
				url,
				title: normalizeWs(str(c.title) ?? ""),
				text: normalizeWs(str(c.citedText) ?? ""),
			});
		}
	}
	const usage = isRecord(response.usage) ? response.usage : {};
	const failures: SearchView["failures"] = [];
	if (Array.isArray(details.failures)) {
		for (const f of details.failures) {
			if (!isRecord(f)) continue;
			failures.push({
				provider: str(f.label) ?? str(f.provider) ?? "?",
				reason: str(f.reason) ?? "",
			});
		}
	}
	return {
		answer: str(response.answer)?.trim() ?? "",
		sources,
		citations,
		related: strings(response.relatedQuestions),
		queries: strings(response.searchQueries),
		provider: str(response.provider) ?? "",
		model: str(response.model) ?? "",
		authMode: str(response.authMode) ?? "",
		usage: {
			input: num(usage.inputTokens),
			output: num(usage.outputTokens),
			total: num(usage.totalTokens),
			searches: num(usage.searchRequests),
		},
		failures,
		error: str(details.error) ?? "",
	};
}

function Summary({ args }: ToolRenderProps): ReactNode {
	const { t } = useTranslation();
	const query = str(args.query);
	const recency = str(args.recency);
	return (
		<>
			{query === null ? (
				<InvalidArg what="query" />
			) : (
				<span className="tv-pattern">{truncate(normalizeWs(query), 80)}</span>
			)}
			{recency && (
				<Badge>
					{(RECENCY as readonly string[]).includes(recency)
						? t(
								`toolRender.webSearch.recency.${recency as (typeof RECENCY)[number]}`,
							)
						: recency}
				</Badge>
			)}
		</>
	);
}

/** 头部读数：前三个不同站点的标记 + 来源数；搜索中写「搜索中」；失败时红字。 */
function Meta({ result, running }: ToolRenderProps): ReactNode {
	const { t } = useTranslation();
	if (running && !result)
		return (
			<span className="tv-ws-live">{t("toolRender.webSearch.searching")}</span>
		);
	const view = viewOf(detailsRecord(result));
	if (!view) return null;
	if (result?.isError || (view.error && view.sources.length === 0))
		return (
			<span className="tv-meta-err">{t("toolRender.webSearch.noResults")}</span>
		);
	// 每个站点取第一条来源的原始地址：标记按显示主机去重，图标按地址本身的主机名取
	const sites = new Map<string, string>();
	for (const s of view.sources)
		if (s.host && !sites.has(s.host)) sites.set(s.host, s.url);
	if (view.sources.length === 0)
		return view.answer ? null : (
			<span className="tv-meta-warn">
				{t("toolRender.webSearch.noResults")}
			</span>
		);
	return (
		<>
			<span className="tv-ws-stack" aria-hidden="true">
				{[...sites].slice(0, 3).map(([host, url]) => (
					<SiteMark key={host} url={url} label={host} />
				))}
			</span>
			<span>
				{t("toolRender.webSearch.sources", { count: view.sources.length })}
			</span>
		</>
	);
}

/** 输入：像一个搜索框，查询全文 + 时效、条数等选项。 */
function Input({ args }: ToolRenderProps): ReactNode {
	const { t } = useTranslation();
	const query = str(args.query);
	const recency = str(args.recency);
	const limit = num(args.limit) ?? num(args.num_search_results);
	if (query === null) return null;
	return (
		<div className="tv-ws-query">
			<Icon name="search" size={14} className="tv-ws-query-icon" />
			<span className="tv-ws-query-text">{query}</span>
			{recency && (RECENCY as readonly string[]).includes(recency) && (
				<span className="tv-ws-query-opt">
					{t(
						`toolRender.webSearch.recency.${recency as (typeof RECENCY)[number]}`,
					)}
				</span>
			)}
			{limit !== null && (
				<span className="tv-ws-query-opt">
					{t("toolRender.webSearch.limit", { count: limit })}
				</span>
			)}
		</div>
	);
}

/** 有地址的来源是外链，没有的只是一块。 */
function SourceLink({
	source,
	className,
	title,
	children,
}: {
	source: Source;
	className: string;
	title?: string;
	children: ReactNode;
}): ReactNode {
	return source.url ? (
		<a
			className={className}
			href={source.url}
			target="_blank"
			rel="noopener noreferrer"
			title={title ?? source.url}
		>
			{children}
		</a>
	) : (
		<div className={className} title={title}>
			{children}
		</div>
	);
}

/** 答案下的来源：带序号的紧凑卡片（站点、时效、两行标题），摘要放进悬停提示。 */
function SourceCard({
	source,
	index,
}: {
	source: Source;
	index: number;
}): ReactNode {
	const { t } = useTranslation();
	const title =
		source.title ||
		source.host ||
		source.url ||
		t("toolRender.webSearch.untitled");
	const meta = [source.host, source.age].filter(Boolean).join(" · ");
	return (
		<SourceLink
			source={source}
			className="tv-ws-src"
			title={[title, source.snippet, source.url].filter(Boolean).join("\n\n")}
		>
			<span className="tv-ws-src-head">
				<span className="tv-ws-src-num">{index + 1}</span>
				<SiteMark url={source.url} label={source.host || title} />
				<span className="tv-ws-src-meta">{meta}</span>
			</span>
			<span className="tv-ws-src-title">{title}</span>
		</SourceLink>
	);
}

/** 结果列表的一行：站点标记，主机 › 路径 + 作者与时效，标题，摘要（查询词加粗）。 */
function ResultRow({
	source,
	pattern,
}: {
	source: Source;
	pattern: RegExp | null;
}): ReactNode {
	const { t } = useTranslation();
	const title =
		source.title ||
		source.host ||
		source.url ||
		t("toolRender.webSearch.untitled");
	const crumbs = crumbsOf(source.url);
	const facts = [truncate(source.author, 32), source.age].filter(Boolean);
	return (
		<SourceLink source={source} className="tv-ws-row">
			<SiteMark url={source.url} label={source.host || title} />
			<span className="tv-ws-row-main">
				<span className="tv-ws-row-where">
					<span className="tv-ws-row-url">
						<span className="tv-ws-row-host">{source.host || source.url}</span>
						{crumbs && <span className="tv-ws-row-path"> › {crumbs}</span>}
					</span>
					{facts.length > 0 && (
						<span className="tv-ws-row-facts">{facts.join(" · ")}</span>
					)}
				</span>
				<span className="tv-ws-row-title">{title}</span>
				{source.snippet && (
					<span className="tv-ws-row-snippet">
						{highlighted(source.snippet, pattern)}
					</span>
				)}
			</span>
		</SourceLink>
	);
}

/** 来源区：有答案时是紧凑卡片网格，否则是结果列表；都只先显示前几条。 */
function Sources({
	view,
	pattern,
}: {
	view: SearchView;
	pattern: RegExp | null;
}): ReactNode {
	const { t } = useTranslation();
	const [all, setAll] = useState(false);
	const grid = view.answer !== "";
	const limit = grid ? GRID_LIMIT : LIST_LIMIT;
	// 只多出一两条时直接全显示，不值得多一次点击
	const capped = view.sources.length > limit + 1 && !all;
	const shown = capped ? view.sources.slice(0, limit) : view.sources;
	const items = shown.map((source, i) =>
		grid ? (
			<SourceCard key={`${i}:${source.url}`} source={source} index={i} />
		) : (
			<ResultRow key={`${i}:${source.url}`} source={source} pattern={pattern} />
		),
	);
	return (
		<div className="tv-ws-block">
			{grid && (
				<SectionLabel count={view.sources.length}>
					{t("toolRender.webSearch.sourcesTitle")}
				</SectionLabel>
			)}
			<div className={grid ? "tv-ws-sources" : "tv-ws-rows"}>{items}</div>
			{view.sources.length > limit + 1 && (
				<button
					type="button"
					className="tv-ws-more"
					aria-expanded={!capped}
					onClick={() => setAll(capped)}
				>
					{capped
						? t("toolRender.webSearch.more", {
								count: view.sources.length - limit,
							})
						: t("toolRender.collapse")}
					<Icon name="chevronDown" size={11} className="tv-ws-more-chev" />
				</button>
			)}
		</div>
	);
}

function SectionLabel({
	children,
	count,
}: {
	children: ReactNode;
	count?: number;
}): ReactNode {
	return (
		<div className="tv-ws-label">
			{children}
			{count !== undefined && <span className="tv-ws-label-n">{count}</span>}
		</div>
	);
}

/** 搜索中的展开体：几行骨架，形状同结果列表。 */
function Pending(): ReactNode {
	const { t } = useTranslation();
	return (
		<div
			className="tv-ws-pending"
			role="status"
			aria-label={t("toolRender.webSearch.searching")}
		>
			{[0, 1, 2].map((i) => (
				<div key={i} className="tv-ws-skel" aria-hidden="true">
					<i className="tv-ws-skel-mark" />
					<span className="tv-ws-skel-lines">
						<i />
						<i />
						<i />
					</span>
				</div>
			))}
		</div>
	);
}

function Result({ args, result, running }: ToolRenderProps): ReactNode {
	if (running && !result) return <Pending />;
	return <Settled args={args} result={result} />;
}

function Settled({
	args,
	result,
}: Pick<ToolRenderProps, "args" | "result">): ReactNode {
	const { t } = useTranslation();
	const view = viewOf(detailsRecord(result));
	const text = resultTextOf(result).trim();
	// 没有结构化结果（旧转录、提供方异常）：结果文本按 Markdown 渲染，错误按错误样式
	if (!view) {
		if (!text) return null;
		return result?.isError ? (
			<Note tone="err">{text}</Note>
		) : (
			<MarkdownBlock text={text} />
		);
	}
	const usage: string[] = [];
	if (view.usage.input !== null && view.usage.output !== null)
		usage.push(
			t("toolRender.webSearch.tokens", {
				input: formatTokens(view.usage.input),
				output: formatTokens(view.usage.output),
			}),
		);
	else if (view.usage.total !== null)
		usage.push(formatTokens(view.usage.total));
	if (view.usage.searches !== null && view.usage.searches > 0)
		usage.push(
			t("toolRender.webSearch.searches", { count: view.usage.searches }),
		);
	const auth =
		view.authMode === "oauth"
			? "OAuth"
			: view.authMode === "api_key"
				? "API key"
				: view.authMode;
	const provider = [view.model, view.provider !== "none" && view.provider, auth]
		.filter(Boolean)
		.join(" · ");
	const empty =
		!view.answer && view.sources.length === 0 && view.citations.length === 0;
	const query = normalizeWs(str(args.query) ?? "");
	// 「搜索过」只列与输入不同的查询：模型改写、拆分出的那些
	const rewritten = view.queries.filter(
		(q) => normalizeWs(q).toLowerCase() !== query.toLowerCase(),
	);
	const pattern = view.answer ? null : termsPattern([query, ...view.queries]);
	return (
		<>
			{view.failures.length > 0 && (
				<Note tone="warn">
					<span
						title={view.failures
							.map((f) => `${f.provider}: ${f.reason}`)
							.join("\n")}
					>
						{t("toolRender.webSearch.fallback", {
							count: view.failures.length,
						})}
						{": "}
						{view.failures.map((f) => f.provider).join(", ")}
					</span>
				</Note>
			)}
			{(view.error || result?.isError) && (
				<Note tone="err">{view.error || text}</Note>
			)}
			{view.answer && (
				<div className="tv-ws-answer">
					<MarkdownBlock text={view.answer} />
				</div>
			)}
			{empty && !view.error && !result?.isError && (
				<div className="tv-ws-empty">
					<Icon name="search" size={14} />
					{t("toolRender.webSearch.noResults")}
				</div>
			)}
			{view.sources.length > 0 && <Sources view={view} pattern={pattern} />}
			{view.citations.length > 0 && (
				<div className="tv-ws-block">
					<SectionLabel count={view.citations.length}>
						{t("toolRender.webSearch.citations")}
					</SectionLabel>
					<div className="tv-ws-cites">
						{view.citations.map((c, i) => (
							<a
								key={`${i}:${c.url}`}
								className="tv-ws-cite"
								href={c.url}
								target="_blank"
								rel="noopener noreferrer"
							>
								<span className="tv-ws-cite-title">
									<SiteMark url={c.url} label={hostOf(c.url) || c.url} />
									{c.title || hostOf(c.url) || c.url}
								</span>
								{c.text && <q className="tv-ws-cite-text">{c.text}</q>}
							</a>
						))}
					</div>
				</div>
			)}
			{view.related.length > 0 && (
				<div className="tv-ws-block">
					<SectionLabel>{t("toolRender.webSearch.related")}</SectionLabel>
					<div className="tv-ws-related">
						{view.related.map((q, i) => (
							<span key={i} className="tv-ws-related-item">
								<Icon name="arrowUpRight" size={11} />
								{q}
							</span>
						))}
					</div>
				</div>
			)}
			{rewritten.length > 0 && (
				<div className="tv-ws-foot-queries">
					{t("toolRender.webSearch.queries")}
					{rewritten.map((q, i) => (
						<span key={i} className="tv-ws-foot-query">
							{q}
						</span>
					))}
				</div>
			)}
			{(provider || usage.length > 0) && (
				<div className="tv-ws-foot">
					{provider && <span>{provider}</span>}
					{usage.map((u) => (
						<span key={u}>{u}</span>
					))}
				</div>
			)}
		</>
	);
}

export const webSearchRenderer: ToolRenderer = { Summary, Meta, Input, Result };
