/** 合着的那一行里，标题后面露什么。每一类只露它最有用的那样东西。 */
import {
	Fragment,
	type ReactNode,
	useContext,
	useLayoutEffect,
	useMemo,
	useRef,
	useState,
} from "react";
import { ThreadFace } from "../../components/rail/thread-face";
import { TranscriptContext } from "../../components/transcript/context";
import { FileTypeIcon } from "../../components/ui/FileTypeIcon";
import { parseTitleCard } from "../../lib/title";
import { keepRoom } from "../../lib/use-expand";
import { useIndex } from "../../state/stores";
import { toolFacts } from "../facts";
import { Shots, SiteMark } from "../parts";
import {
	AgentTag,
	rosterOf,
	taskDetails,
	taskItems,
	viewOf,
} from "../registry";
import { askPreview } from "../tools/ask";
import { ciFailed } from "../tools/github-ci";
import { jobsOf } from "../tools/job";
import { runningStep, StepText } from "../tools/pseudo";
import {
	detailsRecord,
	hostOf,
	isRecord,
	resultImagesOf,
	resultTextOf,
	str,
} from "../util";
import { moodOf } from "./faces";
import {
	argWord,
	baseOf,
	failLines,
	filesOfCmd,
	gistOf,
	hitsOf,
	idleWait,
	jobSay,
	lastLines,
	mcpVerb,
	parseCmd,
	plainError,
	planOf,
	type StepKind,
	type StepProps,
	saysFailed,
	testsOf,
} from "./info";
import { useOnStage } from "./live";
import { say } from "./say";
import { Tint } from "./tint";
import { gistArg, verbOf } from "./verbs";

/** 站点图标：和点开后的来源列表用同一个组件，取不到图标时是首字母 */
const Site = ({ host }: { host: string }) => (
	<SiteMark url={`https://${host}`} label={host.replace(/^www\./, "")} />
);

const Query = ({ text, where }: { text: string; where?: string }) => (
	<>
		<code className="ro-query">
			<Tint text={text} as="query" />
		</code>
		{where && (
			<span className="ro-dim ro-where">
				<Tint text={where} as="path" />
			</span>
		)}
	</>
);

function Files({ p }: { p: StepProps }) {
	const { name, args, result } = p.renderProps;
	const facts = useMemo(
		() => toolFacts({ name, args, result }),
		[name, args, result],
	);
	return (
		<FileNames files={facts.changed.length > 0 ? facts.changed : facts.files} />
	);
}

/** 名字之间的空 */
const NAME_GAP = 10;

/** 只占一行：按完整的名字放，放不下的写「还有 N 个」。`quiet` 是看代码的命令，颜色更淡。 */
export function FileNames({
	files,
	quiet = false,
}: {
	files: readonly string[];
	quiet?: boolean;
}) {
	const ref = useRef<HTMLSpanElement>(null);
	const [fit, setFit] = useState({ shown: files.length, basis: 0 });
	// biome-ignore lint/correctness/useExhaustiveDependencies: 文件多了一个就重新量
	useLayoutEffect(() => {
		const el = ref.current;
		if (!el) return;
		const measure = () => {
			const names = [...el.querySelectorAll<HTMLElement>(".ro-name")].map(
				// 第一个可能正被压窄，按文字本来的宽度算
				(n) => {
					const text = n.lastElementChild as HTMLElement;
					return n.offsetWidth + text.scrollWidth - text.clientWidth;
				},
			);
			const more = el.querySelector<HTMLElement>(".ro-more")?.offsetWidth ?? 0;
			const sum = (n: number) =>
				names.slice(0, n).reduce((a, w) => a + w, 0) + NAME_GAP * (n - 1);
			let shown = names.length;
			if (sum(shown) > el.clientWidth + 1)
				do shown--;
				while (shown > 1 && sum(shown) + NAME_GAP + more > el.clientWidth + 1);
			// 第一个名字放得下，这一格就和标题同排；宽度不随露了几个变，量一次就稳
			const basis = Math.min(
				sum(names.length),
				(names[0] ?? 0) + NAME_GAP + more,
			);
			setFit((v) =>
				v.shown === shown && v.basis === basis ? v : { shown, basis },
			);
		};
		measure();
		if (typeof ResizeObserver === "undefined") return;
		const ro = new ResizeObserver(measure);
		ro.observe(el);
		// 字体晚到，名字的宽度会变
		void document.fonts?.ready.then(measure);
		return () => ro.disconnect();
	}, [files.length]);
	const left = files.length - fit.shown;
	return (
		<span
			ref={ref}
			className="ro-files"
			data-quiet={quiet ? "" : undefined}
			title={files.map(baseOf).join(say("listSep"))}
			style={{ width: fit.basis || undefined }}
		>
			{files.map((f, i) => (
				<span
					className="ro-name"
					key={f}
					aria-hidden={i >= fit.shown}
					data-off={i >= fit.shown ? "" : undefined}
				>
					<FileTypeIcon name={baseOf(f)} size={14} />
					<span>{baseOf(f)}</span>
				</span>
			))}
			{files.length > 1 && (
				<span
					className="ro-more"
					aria-hidden={left === 0}
					data-off={left === 0 ? "" : undefined}
				>
					{say("more", { count: left || files.length - 1 })}
				</span>
			)}
		</span>
	);
}

/** 等的是谁、结局如何。说明里已经写了在等谁的，只写结局；没过的原因在出错的那一步上 */
function Waited({ p }: { p: StepProps }) {
	const { result, partial } = p.renderProps;
	const jobs = jobsOf(detailsRecord(result ?? partial));
	if (jobs.length === 0) {
		const idle = idleWait(resultTextOf(result));
		if (idle) return <span className="ro-dim">{idle.say}</span>;
		// 等的不是任务（等 PR 的检查）：写它等的对象
		return p.renderProps.name === "wait" ? null : <Plain p={p} />;
	}
	const named = Boolean(p.intent) && jobs.length === 1;
	const says = jobs
		.map((j) => {
			const bad = j.status === "failed" || saysFailed(jobSay(j));
			const end = bad
				? say("waitFailed")
				: j.status === "running" && result
					? say("unfinished")
					: "";
			return {
				id: j.id,
				what: named ? "" : j.intent || j.label || j.id,
				end,
				bad,
			};
		})
		.filter((s) => s.what || s.end);
	return says.length > 0 ? (
		<span className="ro-dim">
			{says.map((s, i) => (
				<Fragment key={s.id}>
					{i > 0 && say("listSep")}
					{s.what}
					{s.what && s.end && " "}
					{s.end && <i data-tk={s.bad ? "e" : undefined}>{s.end}</i>}
				</Fragment>
			))}
		</span>
	) : null;
}

function Crew({ p }: { p: StepProps }) {
	const items = taskItems(p.renderProps.args);
	const { results, progress } = taskDetails(p.renderProps);
	const roster = rosterOf(results, progress);
	return items.slice(0, 5).map((it, i) => {
		const row = roster[i];
		const rec = row?.kind === "result" ? row.res : row?.p;
		const agent = it.agent ?? (rec && str(rec.agent)) ?? "task";
		const mood =
			!row && (p.status === "err" || p.status === "pending")
				? p.status === "err"
					? "failed"
					: "unknown"
				: moodOf(
						row,
						p.renderProps.result !== undefined && p.status !== "deny",
					);
		return (
			<span className="ro-who" key={i} data-mood={mood}>
				<AgentTag
					agent={agent}
					state={mood}
					host={p.renderProps.host}
					size={20}
				/>
				<span>{it.name ?? (rec && str(rec.id)) ?? agent}</span>
			</span>
		);
	});
}

/** 派给、发给别的线程。一条线程时露它的头像和标题；发给几条、发给 Space 的用原来的写法，几条没发出也在里面 */
function Talk({ p }: { p: StepProps }) {
	const { args, result } = p.renderProps;
	const d = detailsRecord(result);
	const many = Array.isArray(d?.threadIds)
		? d.threadIds
		: Array.isArray(args.threadIds)
			? args.threadIds
			: [];
	const id =
		str(d?.threadId) ??
		str(many[0]) ??
		str(args.threadId) ??
		str(args.thread) ??
		"";
	const thread = useIndex((s) => s.threads[id]);
	const agent = /^agent:\/\/([\w.-]+)/.exec(str(args.path) ?? "")?.[1];
	if (agent) return <span className="ro-dim ro-long">{agent}</span>;
	if (!thread || many.length > 1)
		return (
			<span className="ro-dim ro-long">
				<p.renderer.Summary {...p.renderProps} />
			</span>
		);
	const title = parseTitleCard(thread.title).text;
	const said = str(args.title) ?? str(args.message) ?? str(args.prompt);
	return (
		<>
			<span className="ro-who">
				<ThreadFace thread={thread} size={20} />
				<span>{title}</span>
			</span>
			{said && said !== title && (
				<span className="ro-dim ro-long">{said.split("\n")[0]}</span>
			)}
			{args.steer === true && (
				<span className="ro-dim ro-fix">{say("steered")}</span>
			)}
			{str(args.replyTo) && (
				<span className="ro-dim ro-fix">{say("replied")}</span>
			)}
			{args.needsReply === true && (
				<span className="ro-dim ro-fix">{say("wantsReply")}</span>
			)}
		</>
	);
}

/** 没有专门写法的工具：用它自己的摘要；标题已经写了动作时，摘要开头那个动作不再写。 */
const Plain = ({ p }: { p: StepProps }) => (
	<span
		className="ro-any"
		data-verb={verbOf(p.renderProps.name, p.renderProps.args) ? "" : undefined}
	>
		<p.renderer.Summary {...p.renderProps} />
	</span>
);

/** 记忆后面跟着的编号、范围、日期、把握：点开再看 */
const MEMO_TAIL =
	/(?:\s*(?:\(id:[^)]*\)|\[[\w:-]+\]|\(\d{4}-\d\d-\d\d[^)]*\)|c:[\d.]+))+$/;
const MEMO = /^(.*?)\s*(?:\[\w+\])?\s*(?:\((\d{4}-\d\d-\d\d)[^)]*\))?$/;

export function RowObject({
	p,
	kind,
}: {
	p: StepProps;
	kind: StepKind;
}): ReactNode {
	const { name, args, result } = p.renderProps;
	switch (kind) {
		case "cmd": {
			const raw = str(args.command) ?? str(args.cmd) ?? "";
			if (!raw) {
				const what = gistArg(name, args) ?? "";
				return what ? <span className="ro-dim ro-long">{what}</span> : null;
			}
			const cmd = parseCmd(raw);
			// 内嵌脚本：程序名说明不了什么，写它碰了哪些文件；认不出就写几行
			if (cmd.script && !cmd.line.startsWith("cat"))
				return cmd.script.files.length > 0 ? (
					<FileNames files={cmd.script.files} />
				) : (
					<span className="ro-dim">
						{say("scriptLines", {
							lang: cmd.script.lang || say("script"),
							count: cmd.script.count,
						})}
					</span>
				);
			// 用 cat 写文件：写的是哪个文件
			const into = /^cat\s*>+\s*([\w./~-]+)/.exec(cmd.line)?.[1];
			if (into) return <FileNames files={[into]} />;
			// 已经有说明时，露它碰的文件；原命令点开或悬停再看
			const files = p.intent ? filesOfCmd(raw) : [];
			if (files.length > 0) return <FileNames files={files} quiet />;
			return (
				<code className="ro-cmd">
					<Tint
						text={gistOf(cmd.line).replace(/\s+/g, " ").slice(0, 220)}
						as="shell"
					/>
				</code>
			);
		}
		case "script": {
			const code = str(args.code) ?? str(args.source) ?? "";
			const cells = Array.isArray(args.cells) ? args.cells : [];
			const first = cells.find(isRecord);
			const line = (code || (str(first?.code) ?? ""))
				.trim()
				.split("\n")
				.find((l) => l.trim() && !/^\s*(?:import\b|from\b|#|\/\/)/.test(l));
			const lang = str(args.language) ?? str(first?.language) ?? undefined;
			return (
				<>
					{!line && lang && <span className="ro-dim">{lang}</span>}
					{line && (
						<code className="ro-cmd" title={lang}>
							<Tint text={line.trim().slice(0, 220)} as="code" />
						</code>
					)}
					{cells.length > 1 && (
						<span className="ro-dim ro-fix">
							{say("cells", { count: cells.length })}
						</span>
					)}
				</>
			);
		}
		case "search": {
			const h = hitsOf(p.renderProps);
			const file = str(args.file);
			if (name === "lsp" && file && !h.query)
				return <FileNames files={[file]} />;
			return h.query ? <Query text={h.query} where={h.where} /> : null;
		}
		case "edit": {
			const op = Array.isArray(args.ops) ? args.ops.find(isRecord) : undefined;
			if (name === "ast_edit" && op)
				return (
					<>
						<Query text={str(op.pat) ?? ""} />
						<span className="ro-dim ro-fix">{say("replacedBy")}</span>
						<Query text={str(op.out) ?? ""} />
					</>
				);
			return <Files p={p} />;
		}
		case "test": {
			const n = testsOf(p.renderProps);
			return n ? (
				<>
					{n.failed > 0 && (
						<b className="ro-bad">{say("testsFailed", { count: n.failed })}</b>
					)}
					{n.passed > 0 && (
						<span className="ro-good">
							{say("testsPassed", { count: n.passed })}
						</span>
					)}
					{n.skipped > 0 && (
						<span className="ro-skip">
							{say("testsSkipped", { count: n.skipped })}
						</span>
					)}
				</>
			) : null;
		}
		case "wait":
			return <Waited p={p} />;
		case "web": {
			if (name === "web_search") {
				const hosts = [
					...new Set(
						viewOf(detailsRecord(result))
							?.sources.filter((s) => s.url)
							.map((s) => s.host),
					),
				];
				return (
					<>
						<Query text={str(args.query) ?? ""} />
						{hosts.length > 0 && (
							<span className="ro-sites">
								{hosts.slice(0, 4).map((h) => (
									<Site key={h} host={h} />
								))}
							</span>
						)}
					</>
				);
			}
			const url = str(args.url) ?? "";
			return (
				<span className="ro-url">
					<Site host={hostOf(url)} />
					<span>{url.replace(/^https?:\/\/(?:www\.)?/, "")}</span>
				</span>
			);
		}
		case "image": {
			const shots = resultImagesOf(result);
			const url = str(detailsRecord(result)?.url) ?? str(args.url);
			const words = str(args.subject) ?? str(args.prompt);
			const code = str(args.code);
			if (code && !url)
				return (
					<>
						<Shots images={shots.slice(0, 1)} />
						<code className="ro-cmd">
							<Tint text={code.trim().split("\n")[0] ?? ""} as="code" />
						</code>
					</>
				);
			return (
				<>
					<Shots images={shots.slice(0, 4)} />
					{url ? (
						<span className="ro-url">
							<span>{url.replace(/^https?:\/\//, "")}</span>
						</span>
					) : (
						words && <span className="ro-dim ro-long">{words}</span>
					)}
				</>
			);
		}
		case "agent":
			return <Crew p={p} />;
		case "thread":
			return <Talk p={p} />;
		case "todo": {
			const now = planOf(result)?.near.find((n) => n.state === "now");
			return now ? <span className="ro-dim ro-long">{now.text}</span> : null;
		}
		case "memory": {
			if (name === "memory_edit") break;
			const items = Array.isArray(args.items) ? args.items : [];
			const first =
				name === "retain"
					? items.map((x) => (isRecord(x) ? str(x.content) : null))[0]
					: resultTextOf(result)
							.split("\n")
							.find((l) => /^\s*(?:[-*]|\d+\.)\s/.test(l))
							?.replace(/^\s*(?:[-*]|\d+\.)\s+/, "");
			const m =
				first && p.status === "ok"
					? MEMO.exec(first.replace(MEMO_TAIL, ""))
					: null;
			return m ? (
				<q className="ro-quote">{m[1]}</q>
			) : (
				<span className="ro-dim ro-long">
					{str(args.query) ?? str(args.content) ?? ""}
				</span>
			);
		}
		case "mcp": {
			const given = Object.entries(args).find(
				([k, v]) => k !== "i" && typeof v === "string",
			);
			return (
				<>
					<span
						className="ro-tag"
						title={p.mcp ? `${p.mcp.server} / ${p.mcp.tool}` : undefined}
					>
						{p.mcp?.server.replace(/^./, (c) => c.toUpperCase())}
						{/* 标题只写得出「调用」时，工具名是唯一的线索 */}
						{p.mcp && !p.intent && !mcpVerb(p.mcp.tool) && ` · ${p.mcp.tool}`}
					</span>
					{given && (
						<span className="ro-dim" title={argWord(given[0])}>
							{String(given[1]).replace(/\s+/g, " ").slice(0, 200)}
						</span>
					)}
				</>
			);
		}
		case "github": {
			const op = str(args.op);
			const repo = str(args.repo);
			const q = str(args.query);
			const path = str(args.path);
			if (!op || !(q || path || str(args.title) || str(args.branch))) break;
			return (
				<>
					{q && <Query text={q} />}
					{path && <FileNames files={[path]} />}
					{!q && !path && (
						<span className="ro-dim ro-long">
							{str(args.title) ?? str(args.branch)}
						</span>
					)}
					{repo && <span className="ro-dim">{repo}</span>}
				</>
			);
		}
		default: {
			if (name === "ask") {
				const got = askPreview(p.renderProps);
				if (got)
					return (
						<>
							<span className="ro-dim">{got.question}</span>
							<span className="ro-answer">{got.answer}</span>
							{got.total > 1 && (
								<span className="ro-dim ro-fix">
									{say("questions", { count: got.total })}
								</span>
							)}
						</>
					);
			}
			const gist = /^(?:read|update|restore|delete)_artifact/.test(name)
				? (str(detailsRecord(result)?.title) ??
					/"title":"([^"]*)"/.exec(resultTextOf(result))?.[1] ??
					"")
				: gistArg(name, args);
			if (gist !== undefined)
				return gist ? <span className="ro-dim ro-long">{gist}</span> : null;
		}
	}
	return <Plain p={p} />;
}

/** 在跑的步骤露最新三行，高度固定：一出输出就占好三行，之后不再长高。 */
const TAIL_ROWS = 3;

export function LiveTail({ p }: { p: StepProps }): ReactNode {
	const scope = useContext(TranscriptContext)?.threadId ?? "";
	const ref = useRef<HTMLDivElement>(null);
	const details = p.renderProps.partial?.details;
	const step = useMemo(() => runningStep(details), [details]);
	const lines = lastLines(p.partial, step ? TAIL_ROWS - 1 : TAIL_ROWS);
	const now = step?.segments.map((s) => s.text).join("") ?? "";
	const on = useOnStage(
		scope,
		p.id,
		now || lines.length > 0 ? `${now}\n${p.partial}` : "",
	);
	const shown = (step !== null || lines.length > 0) && on;
	// 跑完、或轮到别的步骤露：撤掉的高度先要成留白，正在看的位置不动
	useLayoutEffect(() => {
		const el = ref.current;
		if (!shown || !el) return;
		const h = el.offsetHeight;
		const card = el.closest<HTMLElement>(".tv-card");
		return () => {
			if (card?.isConnected) keepRoom(card, h);
		};
	}, [shown]);
	return shown ? (
		<div
			ref={ref}
			className="sp-peek sp-tail"
			data-rows={lines.length > 0 ? undefined : 1}
		>
			{step && (
				<span className="sp-now">
					<StepText row={step} />
				</span>
			)}
			{lines.map((l, i) => (
				<span key={i}>{l}</span>
			))}
		</div>
	) : null;
}

/** 合着也露的报错。`output` 是后台任务的输出 */
export function errorPeek(
	p: StepProps,
	kind: StepKind,
	output?: string,
): string[] {
	const { result } = p.renderProps;
	const ci = p.renderProps.name === "github_ci_wait" ? ciFailed(result) : null;
	if (ci)
		return [
			ci.length > 0
				? say("notPassed", { what: ci.join(say("listSep")) })
				: say("waitFailed"),
		];
	// 等来的失败、子 agent 的失败：原因在它们自己的记录里
	const given =
		kind === "wait"
			? jobsOf(detailsRecord(result)).filter(
					(j) => j.status === "failed" || saysFailed(jobSay(j)),
				)
			: kind === "agent"
				? taskDetails(p.renderProps).results.map((r) => ({
						errorText: str(r.error) ?? "",
						resultText: "",
					}))
				: [];
	// 单独给出的报错，开头那句就是原因；后面是细项
	const told = given
		.flatMap((j) => (j.errorText ?? "").split("\n"))
		.find((l) => l.trim());
	if (told) return [plainError(told.trim())];
	const said = given.find((j) => j.resultText?.trim())?.resultText;
	return failLines(result, said || output);
}
