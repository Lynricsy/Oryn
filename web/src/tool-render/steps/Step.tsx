/** 一步。左边一枚瓷片，同一行写做了什么；点开后内容在这一行下面。 */
import { type ReactNode, useContext, useMemo } from "react";
import { DiffNum } from "../../components/changes/DiffNum";
import { TranscriptContext } from "../../components/transcript/context";
import { FileTypeIcon } from "../../components/ui/FileTypeIcon";
import i18n from "../../i18n";
import { revealRow } from "../../lib/reveal-row";
import { elapsedSince } from "../../lib/server-clock";
import { toolFacts } from "../facts";
import { useLiveNow } from "../parts";
import { viewOf } from "../registry";
import { RecoveredContext } from "../step-context";
import { askPreview } from "../tools/ask";
import { jobsOf } from "../tools/job";
import { detailsRecord, num, str } from "../util";
import { Chev } from "./Chev";
import { StepFace, TestFace } from "./faces";
import { fileHead } from "./file";
import {
	actOf,
	denialOf,
	failedJobs,
	hitsOf,
	kindOf,
	mcpTitle,
	nameOf,
	originOf,
	planOf,
	type StepKind,
	type StepProps,
	spell,
	tailFailed,
	testsOf,
	tookOf,
	wordOf,
} from "./info";
import { errorPeek, LiveTail, RowObject } from "./row";
import { say } from "./say";
import { artOf, Tile, type TileState } from "./tile";
import { Tint } from "./tint";

/** 卡片不在对话里（审批卡、设置页） */
const NO_RESULTS: ReadonlyMap<string, unknown> = new Map();
const EDITS = ["edit", "apply_patch", "write", "ast_edit"];

/** 最右边的数：合着时每一类只放最该先知道的那个；点开后给全（截断、退出码、各项计数）。 */
function Reading({ p, kind }: { p: StepProps; kind: StepKind }): ReactNode {
	const { name, args, result } = p.renderProps;
	const took = tookOf(p);
	const lasted =
		// 十秒以内的不写，免得每一行都挂一个数
		took === undefined ||
		(took < 10_000 && !p.open) ||
		p.status === "run" ? null : (
			<span className="sp-num">{spell(took)}</span>
		);
	// 少见的工具合着也用它自己原来的读数：「无问题」「3 个发现」「2 台」
	const own =
		((kind === "misc" &&
			!(name === "ask" && askPreview(p.renderProps) !== null)) ||
			kind === "github" ||
			kind === "mcp" ||
			kind === "thread" ||
			name === "lsp" ||
			name === "ast_edit") &&
		(p.status === "ok" || p.status === "part" || p.status === "run");
	// 改动、待办、测试的数已经是全部，点开也不换
	const full =
		p.open &&
		kind !== "edit" &&
		kind !== "todo" &&
		testsOf(p.renderProps) === null;
	// 几项没过已经写在标题后面，这里只补退出码
	const code = num(detailsRecord(result)?.exitCode);
	if (p.open && kind === "test" && !full && code !== null && code !== 0)
		return (
			<>
				<span className="sp-num sp-own">
					<span className="tv-meta-err">
						{i18n.t("toolRender.lens.exit", { code })}
					</span>
				</span>
				{lasted}
			</>
		);
	if ((own || full) && p.renderer.Meta)
		return (
			<>
				<span className="sp-num sp-own">
					<p.renderer.Meta {...p.renderProps} />
				</span>
				{p.open && lasted}
			</>
		);
	if (kind === "edit" && !own) {
		const { counts, changes = [] } = toolFacts({ name, args, result });
		const { added = 0, removed = 0 } = counts;
		const only = changes.length === 1 ? changes[0] : undefined;
		const op =
			only?.op === "create"
				? "new"
				: only?.op === "delete"
					? "gone"
					: only?.from
						? "moved"
						: undefined;
		return (
			<>
				{op && (
					<span className="rk-op" data-op={op}>
						{say(op)}
					</span>
				)}
				<DiffNum added={added} removed={removed} column />
			</>
		);
	}
	if (kind === "todo") {
		const plan = planOf(result);
		return plan ? (
			<span className="sp-num">
				{plan.done} / {plan.total}
			</span>
		) : null;
	}
	if (kind === "search" && p.status === "ok") {
		const h = hitsOf(p.renderProps);
		if (h.count === 0 || (h.count === null && h.files === 0))
			return <span className="sp-num">{say("noHits")}</span>;
		return (
			<span className="sp-num">
				{h.count !== null && say("hits", { count: h.count })}
				{h.files !== null &&
					(h.count === null || h.files > 1) &&
					`${h.count === null ? "" : " · "}${say("inFiles", { count: h.files })}`}
			</span>
		);
	}
	if (name === "web_search" && p.status === "ok") {
		const n = viewOf(detailsRecord(result))?.sources.length ?? 0;
		return n > 0 ? (
			<span className="sp-num">{say("results", { count: n })}</span>
		) : null;
	}
	return lasted;
}

function State({
	p,
	kind,
	state,
	waiting,
}: {
	p: StepProps;
	kind: StepKind;
	state: TileState;
	waiting: "approval" | "answer" | null;
}): ReactNode {
	const words: Partial<Record<TileState, [string, ReactNode]>> = {
		run: [
			"run",
			p.startedAt === undefined ? (
				say("running")
			) : (
				<Clock since={p.startedAt} key="c" />
			),
		],
		bg: ["run", say("background")],
		ask: [
			"ask",
			say(waiting === "answer" ? "waitingAnswer" : "waitingApproval"),
		],
		// 角标和下面露出的那句报错已经说了，这里只给读屏
		err: ["sr", wordOf(kind)],
		deny: ["warn", denialOf(p.renderProps.result)?.who],
		part: [
			// 旁边的读数已经写了几个没成
			kind !== "edit" && (kind === "thread" || p.open) ? "sr" : "warn",
			say(kind === "edit" ? "editPart" : "part"),
		],
		int: ["warn", say("stopped")],
	};
	const [tone, word] = words[state] ?? [];
	if (!word) return null;
	return (
		<>
			{/* 读屏只在开始跑时报一次，不跟着秒数念 */}
			{tone === "run" && (
				<span role="status" className="sr-only">
					{say(state === "bg" ? "background" : "running")}
				</span>
			)}
			<span
				className={tone === "sr" ? "sr-only" : "sp-state"}
				data-tone={tone}
				aria-hidden={tone === "run" || undefined}
				title={state === "int" ? p.stopNote : undefined}
				data-testid={state === "int" ? "tool-interrupted" : undefined}
			>
				{word}
			</span>
		</>
	);
}

/** 跑了多久：和跑完后的写法一样。 */
export function Clock({ since }: { since: number }): ReactNode {
	const now = useLiveNow(true);
	return (
		<span className="sp-clock">
			{spell(Math.max(1_000, elapsedSince(since, now)))}
		</span>
	);
}

export function Step(given: StepProps): ReactNode {
	const { name, args, result } = given.renderProps;
	const facts = useMemo(
		() => toolFacts({ name, args, result }),
		[name, args, result],
	);
	// 报错但已经有文件写进去：只写成功一部分
	const part =
		given.status === "err" && EDITS.includes(name) && facts.changed.length > 0;
	const denied = useMemo(() => denialOf(result) !== null, [result]);
	// 「running javascript」是没写说明时自动补的，不算说明
	const intent =
		(/^running \w+$/i.test(given.intent ?? "") ? undefined : given.intent) ||
		(name === "eval" ? str(args.title) : null) ||
		undefined;
	const waiting = given.status === "run" ? (given.waiting ?? null) : null;
	const recovered = useContext(RecoveredContext);
	const p: StepProps = {
		...given,
		intent,
		status: part ? "part" : denied ? "deny" : waiting ? "ask" : given.status,
	};
	const kind = kindOf(p.renderProps, p.mcp !== null);
	// 管道吞掉了退出码，但测试自己说有没过的
	if (kind === "test" && p.status === "ok" && testsOf(p.renderProps)?.failed)
		p.status = "err";
	if (kind === "cmd" && p.status === "ok" && tailFailed(p)) p.status = "err";
	// 等来的是没过：一律标出来。原因写在它等的那一步上，那一步不在对话里才由等待自己说
	const toolResults = useContext(TranscriptContext)?.toolResults ?? NO_RESULTS;
	const from =
		kind === "wait" && result
			? failedJobs(result).map((j) => originOf(toolResults, j.id))
			: [];
	if (from.length > 0) p.status = "err";
	const told = from.length > 0 && from.every((id) => id !== null);
	const state: TileState =
		p.status === "run" && result
			? "bg"
			: p.status === "err" &&
					(recovered.has(p.id) ||
						(told && from.every((id) => recovered.has(id as string))))
				? "was"
				: p.status;
	const act = useMemo(
		() =>
			kind === "cmd" || kind === "test" ? actOf(str(args.command) ?? "") : null,
		[kind, args],
	);
	const [glyph, hue] = artOf(
		name,
		kind === "test" && act !== "test" ? "cmd" : kind,
		act,
	);
	const took =
		tookOf(p) ??
		(p.startedAt !== undefined
			? elapsedSince(p.startedAt, Date.now())
			: undefined);
	const title = intent ?? (p.mcp ? mcpTitle(p.mcp.tool) : nameOf(p));
	const file = useMemo(
		() => fileHead(name, args, result, intent),
		[name, args, result, intent],
	);
	return (
		<>
			<button
				type="button"
				className="sp-head"
				data-fold-key={`step:${p.id}`}
				data-ctx-touch=""
				data-kind={kind}
				data-state={state}
				aria-expanded={p.open}
				title={facts.command?.slice(0, 400) ?? p.label}
				onClick={p.onToggle}
				{...stepKeys}
			>
				<Tile
					glyph={glyph}
					hue={hue}
					state={state}
					{...(kind === "wait" && { turn: (took ?? 0) / 3_600_000 })}
					{...(p.mcp && { letter: p.mcp.server })}
				/>
				<span className="sp-main">
					{file ? (
						<span className="sp-title sp-file" title={file.path}>
							<FileTypeIcon
								name={file.path}
								kind={file.folder ? "dir" : undefined}
								size={15}
							/>
							<b>{file.title}</b>
							{file.more > 0 && <i>{say("more", { count: file.more })}</i>}
						</span>
					) : (
						<span className="sp-title">{title}</span>
					)}
					<span className="sp-obj">
						{file?.why && <span className="ro-dim ro-long">{file.why}</span>}
						{(!file || kind === "image") && <RowObject p={p} kind={kind} />}
						{state === "was" && (
							<span className="ro-was">
								{kind === "test" || kind === "wait"
									? say("laterOk")
									: say("laterOkAfter", { what: wordOf(kind) })}
							</span>
						)}
						{p.computer && (
							<span className="ro-tag" data-testid="tool-computer-badge">
								{say("computer")}
							</span>
						)}
					</span>
				</span>
				<span className="sp-read">
					<State p={p} kind={kind} state={state} waiting={waiting} />
					{file?.range && !p.open ? (
						<span className="sp-num">{file.range}</span>
					) : (
						<Reading p={p} kind={kind} />
					)}
				</span>
				<Chev />
			</button>
			{!p.open && !told && peekOf(p, kind, state, jobOutput(p, toolResults))}
			{(p.open || p.closing) && <StepFace p={p} kind={kind} />}
		</>
	);
}

/** 转到后台的那一步，输出在任务自己那里；任务没留下的，去等它的那一步里找 */
function jobOutput(
	p: StepProps,
	results: ReadonlyMap<string, unknown>,
): string | undefined {
	if (!p.job) return undefined;
	if (p.job.output) return p.job.output;
	for (const r of results.values())
		for (const j of jobsOf(detailsRecord(r as never)))
			if (j.id === p.job.id && (j.errorText || j.resultText))
				return j.errorText || j.resultText;
	return undefined;
}

/** 合着时只有这几种情况多露几行：在跑、没成、被拦下、只写进一部分。 */
function peekOf(
	p: StepProps,
	kind: StepKind,
	state: TileState,
	output: string | undefined,
): ReactNode {
	// 自己会画部分结果的工具（进度、名册）不露原文
	if (
		state === "run" &&
		(["cmd", "script", "test"].includes(kind) || !p.renderer.livePartial)
	)
		return <LiveTail p={p} />;
	if (state === "deny") {
		const why = denialOf(p.renderProps.result)?.why;
		return why ? <Peek p={p} lines={[why]} tone="warn" /> : null;
	}
	if (state !== "err" && state !== "part") return null;
	if (kind === "test" && testsOf(p.renderProps)?.failed)
		return <TestFace p={p} className="sp-peek" />;
	return <Peek p={p} lines={errorPeek(p, kind, output)} tone="err" />;
}

const Peek = ({
	p,
	lines,
	tone,
}: {
	p: StepProps;
	lines: string[];
	tone: string;
}) => (
	// biome-ignore lint/a11y/useKeyWithClickEvents: 键盘走卡头的按钮
	// biome-ignore lint/a11y/noStaticElementInteractions: 同上
	<div className="sp-peek" data-tone={tone} onClick={p.onToggle}>
		{lines.map((l) => (
			<span key={l}>{tone === "err" ? <Tint text={l} as="error" /> : l}</span>
		))}
	</div>
);

/** 上下键在步骤之间走，左右键合上、点开。 */
function walk(e: React.KeyboardEvent<HTMLButtonElement>) {
	const at = e.currentTarget;
	const open = at.getAttribute("aria-expanded") === "true";
	if (e.key === "ArrowRight" || e.key === "ArrowLeft") {
		if (open === (e.key === "ArrowLeft")) at.click();
	} else if (e.key === "ArrowDown" || e.key === "ArrowUp") {
		const box = at.closest("[data-testid=transcript]");
		if (!box || at.dataset.clicked !== undefined) return;
		const all = [
			...box.querySelectorAll<HTMLElement>(
				'.sp-head, .rs-paper[data-paper="0"]',
			),
		];
		const next = all[all.indexOf(at) + (e.key === "ArrowDown" ? 1 : -1)];
		if (!next) return;
		next.focus({ preventScroll: true });
		revealRow(box, next);
	} else return;
	e.preventDefault();
}

/** 标题上的按键。点过的标题也有焦点，那时上下键照常滚页面；按键一来 `:focus-visible` 就成立，分不出，自己记。 */
export const stepKeys = {
	onKeyDown: walk,
	onPointerDown: (e: React.PointerEvent<HTMLButtonElement>) => {
		e.currentTarget.dataset.clicked = "";
	},
	onBlur: (e: React.FocusEvent<HTMLButtonElement>) => {
		delete e.currentTarget.dataset.clicked;
	},
};
