/**
 * bash 输出的结构化视图（命令透镜，T11）：测试结果、编译 / lint 诊断、git status / log。
 * 顶部一行给格式名、截断说明与「结构化 / 原文」切换；原文就是原来的输出块。
 * 站内线程里，`路径:行号` 可点（在文件面板打开并跳到该行），失败片段可「引用到输入框」（不发送）；
 * 只读的分享页、没有 orb 的线程只显示文字。
 */
import type { TFunction } from "i18next";
import { type ReactNode, useContext, useMemo, useState } from "react";
import { useTranslation } from "react-i18next";
import { TranscriptContext } from "../../components/transcript/context";
import { resolveLocalPath } from "../../lib/embed-target";
import { threadOrb } from "../../lib/thread-orb";
import { insertIntoComposer } from "../../state/composer-drafts";
import { quoteFence } from "../../state/review-drafts";
import { peekThreadStore } from "../../state/stores";
import { uiStore } from "../../state/ui";
import { Badge, Output, ResultText } from "../parts";
import type { ToolResultLike } from "../types";
import { shortenPath } from "../util";
import {
	type DiagnosticsLens,
	type GitArea,
	type GitLogLens,
	type GitStatusLens,
	type Lens,
	type LensLocation,
	type LensSnippet,
	type LensTruncation,
	type TestCounts,
	type TestsLens,
	testReadout,
	testVerdict,
} from "./index";
import "./lens.css";

export interface BashLens {
	lens: Lens;
	truncated: LensTruncation | null;
}

interface LensActions {
	/** 位置在 orb 上的绝对路径；不可点时 null。 */
	resolve(loc: LensLocation): string | null;
	open(path: string, line?: number): void;
	quote(snippet: LensSnippet): void;
}

function locLabel(loc: LensLocation): string {
	let s = loc.path;
	if (loc.line !== undefined) s += `:${loc.line}`;
	if (loc.column !== undefined) s += `:${loc.column}`;
	return s;
}

/**
 * 站内线程的动作。相对路径的基准：输出自己写明的根目录（vitest / pytest）→ 命令的 `cwd` 参数 → 会话工作目录。
 * 不在转录里（测试、独立渲染）或只读时为 null。
 */
function useLensActions(root: string | undefined, cwd: string | null) {
	const { t } = useTranslation();
	const ctx = useContext(TranscriptContext);
	if (!ctx || ctx.readOnly) return null;
	const threadId = ctx.threadId;
	const threadCwd = peekThreadStore(threadId)?.getState().thread?.cwd;
	const base =
		root ?? (cwd ? resolveLocalPath(cwd, threadCwd) : null) ?? threadCwd;
	const canOpen = threadOrb(threadId) !== null;
	const actions: LensActions = {
		resolve: (loc) =>
			canOpen && !loc.unresolved
				? resolveLocalPath(loc.path, base ?? undefined)
				: null,
		open: (path, line) => uiStore.getState().openFile(threadId, path, line),
		quote: (s) => {
			const body = s.text;
			const where =
				s.location && !body.includes(s.location.path)
					? ` \`${locLabel(s.location)}\``
					: "";
			const head = `${t("toolRender.lens.quotePrefix")}${s.title}${where}`;
			const f = quoteFence(body);
			insertIntoComposer(threadId, [head, f, body, f].join("\n"));
		},
	};
	return actions;
}

function Location({
	loc,
	actions,
}: {
	loc: LensLocation;
	actions: LensActions | null;
}): ReactNode {
	const { t } = useTranslation();
	const label = locLabel({ ...loc, path: shortenPath(loc.path) });
	const abs = actions?.resolve(loc) ?? null;
	if (!actions || !abs) return <span className="tv-lens-loc">{label}</span>;
	return (
		<button
			type="button"
			className="tv-lens-loc tv-lens-loc--link"
			title={t("toolRender.lens.openAt", { path: abs })}
			onClick={() => actions.open(abs, loc.line)}
		>
			{label}
		</button>
	);
}

function QuoteButton({
	snippet,
	actions,
}: {
	snippet: LensSnippet;
	actions: LensActions | null;
}): ReactNode {
	const { t } = useTranslation();
	if (!actions) return null;
	return (
		<button
			type="button"
			className="tv-lens-quote"
			onClick={() => actions.quote(snippet)}
		>
			{t("toolRender.lens.quote")}
		</button>
	);
}

function CountChips({
	counts,
	partial,
}: {
	counts: TestCounts;
	partial: boolean;
}): ReactNode {
	const { t } = useTranslation();
	return (
		<span className="tv-lens-counts">
			{counts.failed > 0 && (
				<span className="tv-lens-err">
					{t("toolRender.lens.failed", { count: counts.failed })}
				</span>
			)}
			<span className="tv-lens-ok">
				{t("toolRender.lens.passed", { count: counts.passed })}
			</span>
			{counts.skipped > 0 && (
				<span>{t("toolRender.lens.skipped", { count: counts.skipped })}</span>
			)}
			{partial && (
				<span className="tv-lens-faint">{t("toolRender.lens.counted")}</span>
			)}
		</span>
	);
}

/** 失败片段：标题、位置、引用按钮，下面是可展开的原文。 */
function SnippetItem({
	snippet,
	actions,
	badge,
	maxLines,
}: {
	snippet: LensSnippet;
	actions: LensActions | null;
	badge?: ReactNode;
	maxLines: number;
}): ReactNode {
	const multiline = snippet.text.includes("\n");
	return (
		<li className="tv-lens-item">
			<div className="tv-lens-item-head">
				{badge}
				<span className="tv-lens-title">{snippet.title}</span>
				{snippet.location && (
					<Location loc={snippet.location} actions={actions} />
				)}
				<QuoteButton snippet={snippet} actions={actions} />
			</div>
			{multiline && <Output text={snippet.text} maxLines={maxLines} />}
		</li>
	);
}

/** 所有包名开头共有的那几段（到 `/` 为止）；只有一个包时没有。 */
function stemOf(names: readonly string[]): string {
	const [first = "", ...rest] = names;
	if (rest.length === 0) return "";
	let end = first.lastIndexOf("/") + 1;
	for (const n of rest)
		while (end > 0 && !n.startsWith(first.slice(0, end)))
			end = first.lastIndexOf("/", end - 2) + 1;
	return first.slice(0, end);
}

/** 一个包一行。手机上放不下时省掉共有的开头和中间，留住最后一段；点名字看全名。 */
function PackageRow({
	name,
	ok,
	note,
	stem,
}: {
	name: string;
	ok: boolean;
	note: string;
	stem: string;
}): ReactNode {
	const [full, setFull] = useState(false);
	const rest = name.slice(stem.length);
	const leaf = rest.lastIndexOf("/") + 1;
	return (
		<li className="tv-lens-row tv-lens-pkg" data-full={full ? "" : undefined}>
			<span className={ok ? "tv-lens-ok" : "tv-lens-err"}>
				{ok ? "ok" : "FAIL"}
			</span>
			{/* biome-ignore lint/a11y/useKeyWithClickEvents: 只是视觉上省略，读屏读到的一直是全名 */}
			{/* biome-ignore lint/a11y/noStaticElementInteractions: 同上 */}
			<span
				className="tv-lens-mono tv-lens-name"
				title={name}
				onClick={() => setFull(!full)}
			>
				{stem && <span className="tv-lens-stem">{stem}</span>}
				{leaf > 0 && <span className="tv-lens-dir">{rest.slice(0, leaf)}</span>}
				<span className="tv-lens-leaf">{rest.slice(leaf)}</span>
			</span>
			<span className="tv-lens-faint">{note}</span>
		</li>
	);
}

function TestsView({
	lens,
	truncated,
	succeeded,
	actions,
}: {
	lens: TestsLens;
	succeeded: boolean;
	truncated: LensTruncation | null;
	actions: LensActions | null;
}): ReactNode {
	const { t } = useTranslation();
	const counts = testReadout(lens, truncated);
	const verdict = testVerdict(lens, truncated, succeeded);
	const stem = useMemo(
		() => stemOf((lens.packages ?? []).map((p) => p.name)),
		[lens],
	);
	return (
		<>
			<div className="tv-lens-head">
				{verdict === "passed" && (
					<Badge tone="ok">{t("toolRender.lens.allPassed")}</Badge>
				)}
				{verdict === "failed" && (
					<Badge tone="err">{t("toolRender.lens.hasFailures")}</Badge>
				)}
				{counts ? (
					<CountChips counts={counts} partial={lens.summary === null} />
				) : verdict !== "passed" ? (
					<span className="tv-lens-faint">
						{t("toolRender.lens.noSummary")}
					</span>
				) : null}
			</div>
			{lens.packages && lens.packages.length > 0 && (
				<ul className="tv-lens-list tv-lens-list--dense">
					{lens.packages.map((p, i) => (
						<PackageRow
							key={i}
							name={p.name}
							ok={p.ok}
							note={p.note}
							stem={stem}
						/>
					))}
				</ul>
			)}
			{lens.failures.length > 0 && (
				<ul className="tv-lens-list" aria-label={t("toolRender.lens.failures")}>
					{lens.failures.map((f, i) => (
						<SnippetItem key={i} snippet={f} actions={actions} maxLines={8} />
					))}
				</ul>
			)}
		</>
	);
}

function DiagnosticsView({
	lens,
	truncated,
	actions,
}: {
	lens: DiagnosticsLens;
	truncated: LensTruncation | null;
	actions: LensActions | null;
}): ReactNode {
	const { t } = useTranslation();
	let errors = 0;
	let warnings = 0;
	for (const d of lens.items)
		if (d.severity === "error") errors++;
		else warnings++;
	const counts = lens.summary ?? { errors, warnings };
	return (
		<>
			<div className="tv-lens-head">
				<span className="tv-lens-counts">
					{counts.errors > 0 && (
						<span className="tv-lens-err">
							{t("toolRender.lens.errors", { count: counts.errors })}
						</span>
					)}
					{counts.warnings > 0 && (
						<span className="tv-lens-warn">
							{t("toolRender.lens.warnings", { count: counts.warnings })}
						</span>
					)}
					{!lens.summary && truncated && (
						<span className="tv-lens-faint">
							{t("toolRender.lens.counted")}
						</span>
					)}
				</span>
			</div>
			<ul className="tv-lens-list">
				{lens.items.map((d, i) => (
					<SnippetItem
						key={i}
						snippet={d}
						actions={actions}
						maxLines={6}
						badge={
							<Badge tone={d.severity === "error" ? "err" : "warn"}>
								{d.code ?? t(`toolRender.lens.severity.${d.severity}`)}
							</Badge>
						}
					/>
				))}
			</ul>
		</>
	);
}

const AREAS: readonly GitArea[] = [
	"unmerged",
	"staged",
	"unstaged",
	"untracked",
];

function GitStatusView({
	lens,
	complete,
	actions,
}: {
	lens: GitStatusLens;
	complete: boolean;
	actions: LensActions | null;
}): ReactNode {
	const { t } = useTranslation();
	return (
		<>
			<div className="tv-lens-head">
				{lens.branch && <span className="tv-lens-mono">{lens.branch}</span>}
				{lens.upstream && (
					<span className="tv-lens-faint">→ {lens.upstream}</span>
				)}
				{lens.ahead > 0 && (
					<span>{t("toolRender.lens.git.ahead", { count: lens.ahead })}</span>
				)}
				{lens.behind > 0 && (
					<span className="tv-lens-warn">
						{t("toolRender.lens.git.behind", { count: lens.behind })}
					</span>
				)}
				{lens.entries.length === 0 && complete && (
					<Badge tone="ok">{t("toolRender.lens.git.clean")}</Badge>
				)}
			</div>
			{AREAS.map((area) => {
				const entries = lens.entries.filter((e) => e.area === area);
				if (entries.length === 0) return null;
				return (
					<section key={area} className="tv-lens-group">
						<div className="tv-lens-group-title">
							{t(`toolRender.lens.git.area.${area}`)} · {entries.length}
						</div>
						<ul className="tv-lens-list tv-lens-list--dense">
							{entries.map((e, i) => (
								<li key={i} className="tv-lens-row">
									<span
										className={`tv-lens-change tv-lens-change--${e.change}`}
									>
										{t(`toolRender.lens.git.change.${e.change}`)}
									</span>
									{e.from && <span className="tv-lens-faint">{e.from} →</span>}
									<Location loc={{ path: e.path }} actions={actions} />
								</li>
							))}
						</ul>
					</section>
				);
			})}
		</>
	);
}

function GitLogView({ lens }: { lens: GitLogLens }): ReactNode {
	return (
		<ul className="tv-lens-list tv-lens-list--dense">
			{lens.commits.map((c, i) => (
				<li key={i} className="tv-lens-commit">
					<span className="tv-lens-mono tv-lens-hash">
						{c.hash.slice(0, 7)}
					</span>
					{c.refs.map((r) => (
						<Badge key={r} tone="accent">
							{r}
						</Badge>
					))}
					<span className="tv-lens-title">{c.subject}</span>
					{(c.author || c.date) && (
						<span className="tv-lens-faint">
							{[c.author?.replace(/\s*<[^>]*>$/, ""), c.date]
								.filter(Boolean)
								.join(" · ")}
						</span>
					)}
				</li>
			))}
		</ul>
	);
}

function truncationText(t: TFunction, tr: LensTruncation): string {
	if (tr.ranges.length > 0 && tr.total !== null)
		return t("toolRender.lens.truncatedRange", {
			ranges: tr.ranges.map((r) => `${r.start}–${r.end}`).join(", "),
			total: tr.total,
		});
	if (tr.head !== null)
		return t("toolRender.lens.truncatedHead", { count: tr.head });
	if (tr.tail !== null)
		return t("toolRender.lens.truncatedTail", { count: tr.tail });
	return t("toolRender.lens.truncated");
}

/** bash 的输出段：结构化视图与原文可切换（默认结构化）。 */
export function LensOutput({
	lensed,
	result,
	succeeded,
	cwd,
}: {
	lensed: BashLens;
	succeeded: boolean;
	result: ToolResultLike | undefined;
	cwd: string | null;
}): ReactNode {
	const { t } = useTranslation();
	const [mode, setMode] = useState<"lens" | "raw">("lens");
	const { lens, truncated } = lensed;
	const actions = useLensActions(
		lens.kind === "tests" ? lens.root : undefined,
		cwd,
	);
	const format =
		lens.kind === "tests" || lens.kind === "diagnostics"
			? lens.format
			: lens.kind;
	return (
		<div className="tv-lens">
			<div className="tv-lens-bar">
				<span className="tv-lens-format">
					{t(`toolRender.lens.format.${format}`)}
				</span>
				{truncated && (
					<span className="tv-lens-trunc" role="note">
						{truncationText(t, truncated)}
					</span>
				)}
				<fieldset
					className="tv-viewswitch"
					aria-label={t("toolRender.lens.label")}
				>
					{(["lens", "raw"] as const).map((v) => (
						<button
							key={v}
							type="button"
							aria-pressed={mode === v}
							onClick={() => setMode(v)}
						>
							{t(`toolRender.lens.mode.${v}`)}
						</button>
					))}
				</fieldset>
			</div>
			{mode === "raw" ? (
				<ResultText result={result} maxLines={12} />
			) : lens.kind === "tests" ? (
				<TestsView
					lens={lens}
					truncated={truncated}
					succeeded={succeeded}
					actions={actions}
				/>
			) : lens.kind === "diagnostics" ? (
				<DiagnosticsView lens={lens} truncated={truncated} actions={actions} />
			) : lens.kind === "git-status" ? (
				<GitStatusView
					lens={lens}
					complete={succeeded && !truncated}
					actions={actions}
				/>
			) : (
				<GitLogView lens={lens} />
			)}
		</div>
	);
}
