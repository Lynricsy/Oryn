/**
 * Tool card chrome + per-tool dispatch. Works in the collab-web app and inside
 * the `<omp-tool-view>` web component embedded in HTML session exports.
 */
import {
	memo,
	type ReactNode,
	type RefObject,
	useCallback,
	useContext,
	useId,
	useLayoutEffect,
	useMemo,
	useRef,
	useState,
} from "react";
import { useTranslation } from "react-i18next";
import { CopyButton } from "../components/ui/CopyButton";
import { useExpand } from "../lib/use-expand";
import { Clip } from "./Clip";
import { Output } from "./parts";
import { baseToolName, isComputerTool, resolveToolRenderer } from "./registry";
import { type SpotlightSource, useSpotlightMenu } from "./SpotlightMenu";
import { OnSheet, TightDiff } from "./step-context";
import { Chev } from "./steps/Chev";
import { kindOf, opensAlone, tailsOut } from "./steps/info";
import { Step } from "./steps/Step";
import {
	mcpOrigin,
	type ToolCommand,
	toolCommandsOf,
	unwrapXdevResult,
	xdevCardOf,
} from "./tools/xdev";
import type {
	ToolJobMark,
	ToolRenderer,
	ToolRenderHost,
	ToolRenderProps,
	ToolResultLike,
} from "./types";
import { isAbortedResult, isRecord, replaceTabs, stripAnsi } from "./util";
import "./tool-render.css";
import "./base.css";
import "./paper.css";
import "./steps.css";
import "./rail.css";
import "./raised.css";

/** omp 线路上工具参数里的意图字段名（原为 `@oh-my-pi/pi-wire` 的 INTENT_FIELD）。 */
const INTENT_FIELD = "i";

export interface ToolViewProps {
	name: string;
	/** Bash 内嵌卡片在原始派发数组里的位置；顶层不传。 */
	commandIndex?: number;
	args?: unknown;
	result?: ToolResultLike;
	/** Tool is still executing (live collab view). */
	running?: boolean;
	/** Model-provided intent (`i`): shown in the header instead of the summary, collapsed or expanded. */
	intent?: string;
	/** Streaming partial output tail while running. */
	partial?: string;
	/** 运行中的结构化部分结果；渲染器声明 `livePartial` 时由它自己展示，替代文本尾巴。 */
	partialResult?: ToolResultLike;
	/** 调用开始执行的时刻（epoch ms，实时视图才有）：运行中头部据此走表，渲染器也拿到它。 */
	startedAt?: number;
	/**
	 * 宿主要求展开（成果、批量展开）；用户点过头部后以用户为准。
	 */
	defaultOpen?: boolean;
	/** 递增时清除用户手动开合态，重新跟随 `defaultOpen`（如 Rewind 模式 Ctrl+O 批量切换）。 */
	expandEpoch?: number;
	/** Host capabilities (sub-session drill-down, …). */
	host?: ToolRenderHost;
	/** 这次调用转入了后台：任务此刻的状态（宿主合成）。头部动态标记，展开体附最近输出与入口。 */
	job?: ToolJobMark;
	/** 卡片根元素的 ref（宿主在上面登记右键菜单）。 */
	rootRef?: (el: HTMLDivElement | null) => void;
	/** 这次调用的 id：直出渲染器（视图）按它取作答、申请帧。 */
	toolCallId?: string;
	/** 参数仍在流式（直出渲染器据此禁用控件、显示骨架）。 */
	streaming?: boolean;
	/** 已收到 `tool_execution_start`。 */
	started?: boolean;
	/** `tool_execution_start` 带来的已修复参数（直出渲染器的规格来源之一，C10）。 */
	liveArgs?: unknown;
	/**
	 * 调用被 agent 崩溃打断（issue #9）：宿主推断（没有结果、不在跑，后面已有崩溃提示）。结果带
	 * `details.orynInterrupted`（orbd 补的出错结果）时卡片自己认出，不必传。
	 */
	interrupted?: boolean;
	/** 停着等主人：批准，或回答 */
	waiting?: "approval" | "answer" | null;
	/** 这次调用用了多久（毫秒） */
	tookMs?: number;
}

function normalizeArgs(raw: unknown): {
	args: Record<string, unknown>;
	intent: string | undefined;
} {
	if (!isRecord(raw)) return { args: {}, intent: undefined };
	const intent =
		typeof raw[INTENT_FIELD] === "string"
			? (raw[INTENT_FIELD] as string).trim()
			: undefined;
	if (!(INTENT_FIELD in raw)) return { args: raw, intent };
	const args: Record<string, unknown> = {};
	for (const k in raw) {
		if (k !== INTENT_FIELD) args[k] = raw[k];
	}
	return { args, intent };
}

/** 解析渲染器、构造参数：有直出渲染器（视图）时直接渲染它，不出卡片外壳；其余走工具卡。 */
export const ToolView = memo(function ToolView(
	props: ToolViewProps,
): ReactNode {
	const { args: outerArgs, intent: argIntent } = normalizeArgs(
		props.name === "ask" && typeof props.args === "string"
			? { html: props.args }
			: props.args,
	);
	// `write` / `read xd://…`：换成真实工具（或设备文档卡）的名字与参数
	const xdev = xdevCardOf({
		name: props.name,
		args: outerArgs,
		result: props.result,
		partialResult: props.partialResult,
	});
	const intent = props.intent?.trim() || argIntent || xdev?.intent;
	const wireName = xdev?.tool ?? props.name;
	const name = baseToolName(wireName);
	const unwrap = (r: ToolResultLike | undefined) =>
		xdev?.unwrap ? unwrapXdevResult(r) : r;
	const result = unwrap(props.result);
	const renderer = resolveToolRenderer(name);
	const renderProps: ToolRenderProps = {
		toolCallId: props.toolCallId,
		name,
		args: xdev?.args ?? outerArgs,
		result,
		running: props.running,
		partial: props.running && !result ? unwrap(props.partialResult) : undefined,
		startedAt: props.startedAt,
		host: props.host,
	};
	// 派发工具可能在外层或解包后的结果里记账。只算最终结果，不把流式帧误判为一次剪裁。
	// 记录不直接显示在卡片上，挂进卡片的右键菜单（见 SpotlightMenu）。
	const read = props.host?.readSpotlight;
	const sources: SpotlightSource[] = [];
	if (typeof read === "function" && props.result && !props.running) {
		sources.push({ result: props.result, commandIndex: props.commandIndex });
		if (
			props.commandIndex === undefined &&
			xdev?.commandIndex !== undefined &&
			result
		)
			sources.push({
				result:
					isRecord(props.result.details) && props.result.details.spotlight
						? { ...result, content: [] }
						: result,
				commandIndex: xdev.commandIndex,
			});
	}
	const spotlight = useSpotlightMenu(read, sources);
	const hostRootRef = props.rootRef;
	const spotlightRef = spotlight.ref;
	const rootRef = useCallback(
		(el: HTMLDivElement | null) => {
			hostRootRef?.(el);
			spotlightRef(el);
		},
		[hostRootRef, spotlightRef],
	);
	const sheet = useContext(OnSheet);
	if (sheet?.body !== undefined)
		return (
			<>
				<div ref={rootRef} className="rs-host">
					{sheet.body}
				</div>
				{spotlight.sheet}
			</>
		);
	if (renderer.Inline)
		return (
			<>
				<renderer.Inline
					{...renderProps}
					toolCallId={props.toolCallId ?? ""}
					streaming={props.streaming}
					started={props.started}
					liveArgs={
						props.liveArgs === undefined
							? undefined
							: normalizeArgs(props.liveArgs).args
					}
					rootRef={rootRef}
				/>
				{spotlight.sheet}
			</>
		);
	// bash 里调用了工具命令、又没有整张换成真实工具：每次调用作为嵌套卡片放在脚本与输出之间
	const commands =
		props.name === "bash" && !xdev
			? toolCommandsOf((props.result ?? props.partialResult)?.details)
			: [];
	return (
		<>
			<ToolCardChrome
				props={props}
				renderer={renderer}
				renderProps={renderProps}
				intent={intent}
				wireName={wireName}
				label={xdev?.label ?? name}
				commands={commands}
				rootRef={rootRef}
			/>
			{spotlight.sheet}
		</>
	);
});

/** 工具卡：头部（图标、名字、意图或摘要、读数、状态）+ 可展开体。 */
function ToolCardChrome({
	props,
	renderer,
	renderProps,
	intent,
	wireName,
	label,
	commands,
	rootRef,
}: {
	/** 卡片根元素的 ref：宿主的右键菜单与卡片自己的 Spotlight 菜单都登记在它上面 */
	rootRef: (el: HTMLDivElement | null) => void;
	props: ToolViewProps;
	renderer: ToolRenderer;
	renderProps: ToolRenderProps;
	intent: string | undefined;
	wireName: string;
	label: string;
	/** bash 脚本里调用的工具命令（嵌套卡片）；其它工具为空。 */
	commands: readonly ToolCommand[];
}): ReactNode {
	const { t } = useTranslation();
	const ownId = useId();
	// 用户点过头部后以用户为准；否则跟随宿主给的 defaultOpen。expandEpoch 变化时清掉手动覆写。
	const [userOpen, setUserOpen] = useState<boolean | null>(null);
	const [prevEpoch, setPrevEpoch] = useState(props.expandEpoch);
	if (props.expandEpoch !== prevEpoch) {
		setPrevEpoch(props.expandEpoch);
		setUserOpen(null);
	}
	// biome-ignore lint/correctness/useExhaustiveDependencies: 见下
	const alone = useMemo(
		() => opensAlone(renderProps),
		// renderProps 每次都是新对象，只看会影响结果的三样
		[renderProps.name, renderProps.args, renderProps.result],
	);
	const auto = alone || props.defaultOpen === true;
	const onSheet = useContext(OnSheet) !== null;
	const open = onSheet || (userOpen ?? auto);
	// 自己开着的编辑收短上下文；人点开的给全。收起途中不换，免得高度跳
	const tight =
		alone && props.defaultOpen !== true && userOpen !== true && !onSheet;
	// 展开体开合：卡片整体按裁切露出 / 收起，下方内容跟着平移（见 lib/use-expand）；收起动画期间仍挂着（aria-expanded 已经是收起）
	const cardRef = useRef<HTMLDivElement | null>(null);
	// 收起时先记下卡头多高：报错那一句叠在它下面淡入
	useLayoutEffect(() => {
		const card = cardRef.current;
		if (!open && card)
			card.style.setProperty(
				"--head",
				`${(card.firstElementChild as HTMLElement | null)?.offsetHeight ?? 0}px`,
			);
	}, [open]);
	const body = useExpand<HTMLDivElement>(open, cardRef, 6);
	// 助手的电脑（M19）：`computer_<x>` 的卡片与 `<x>` 相同（渲染器、图标、类别），头部多一个「电脑」小标
	const computer = isComputerTool(wireName);
	const name = renderProps.name;
	// MCP 工具（顶层或 `xd://mcp__…`）：头部名字写成 server / tool，完整工具名放进 title
	const mcp = mcpOrigin(
		name,
		(renderProps.result ?? renderProps.partial)?.details,
	);

	const folded = renderer.foldedInput?.(renderProps) ?? null;
	const running = props.running === true && !props.result;
	useHoldHeight(
		body.ref,
		open && running && renderer.foldedInput !== undefined,
		folded !== null,
	);

	// 脚本里的调用不单独记输出，输出在外面那张卡里；这里再写一句「没有内容」就错了
	const outside =
		props.commandIndex !== undefined &&
		(mcp !== null || !isRecord((props.result ?? props.partialResult)?.details));
	const job = props.job;
	// orbd 给悬挂调用补的结果（`details.orynInterrupted`）、主人按中断停下的调用也是 isError：按「已中断」显示，不当普通失败
	const resultDetails = props.result?.details;
	const crashed =
		props.interrupted === true ||
		(isRecord(resultDetails) && resultDetails.orynInterrupted === true);
	const interrupted = crashed || isAbortedResult(props.result);
	const outcome = interrupted ? null : renderer.outcome?.(renderProps);
	const isError =
		outcome === "failed" ||
		(props.result?.isError === true &&
			!interrupted &&
			outcome !== "part" &&
			outcome !== "ok");
	// 调用已返回、任务还在后台跑：头部仍是「运行中」
	const status =
		props.running || job?.status === "running"
			? "run"
			: interrupted
				? "int"
				: outcome === "part"
					? "part"
					: isError || job?.status === "failed"
						? "err"
						: props.result
							? "ok"
							: "pending";
	const jobOutput = useMemo(() => {
		const raw = job?.output;
		if (!raw) return "";
		const tail = raw.length > 8192 ? raw.slice(-8192) : raw;
		const cleaned = stripAnsi(replaceTabs(tail));
		return raw.length > 4096 || cleaned.length > 4096
			? `…${cleaned.slice(-4096)}`
			: cleaned;
	}, [job?.output]);
	const setCardRef = useCallback(
		(el: HTMLDivElement | null) => {
			cardRef.current = el;
			rootRef(el);
		},
		[rootRef],
	);

	return (
		<div
			ref={setCardRef}
			data-open={body.shown ? "" : undefined}
			data-closing={body.closing ? "" : undefined}
			data-tool={name}
			data-call={props.toolCallId}
			data-kind={kindOf(renderProps, mcp !== null)}
			data-status={status}
			className={`tv-card${isError ? " tv-card--error" : ""}${status === "int" ? " tv-card--interrupted" : ""}${status === "run" ? " tv-card--running" : ""}`}
		>
			<Step
				id={props.toolCallId ?? ownId}
				renderer={renderer}
				renderProps={renderProps}
				intent={intent}
				computer={computer}
				mcp={mcp}
				status={status}
				job={job}
				open={open}
				closing={body.closing}
				startedAt={props.running ? props.startedAt : undefined}
				tookMs={props.tookMs}
				waiting={props.waiting}
				label={mcp ? `${mcp.server} / ${mcp.tool}` : label}
				stopNote={
					status === "int"
						? t(
								crashed
									? "toolRender.interruptedHint"
									: "toolRender.abortedHint",
							)
						: undefined
				}
				partial={props.partial ?? ""}
				onToggle={() => setUserOpen(!open)}
			/>
			{body.shown && (
				<div ref={body.ref} className="tv-body">
					{/* 标题写的是人话，真正调的是哪个方法在这里 */}
					{mcp && (
						<code className="fx-origin">{`${mcp.server} / ${mcp.tool}`}</code>
					)}
					{renderer.Input && folded === null && (
						<ToolSection
							kind="in"
							label={t("toolRender.input")}
							clip={!renderer.clipsInput}
						>
							<renderer.Input {...renderProps} />
						</ToolSection>
					)}
					{commands.length > 0 && (
						<ToolCommandsSection
							commands={commands}
							running={props.running === true && !props.result}
							expandEpoch={props.expandEpoch}
							host={props.host}
						/>
					)}
					{running && !renderer.livePartial && props.partial && (
						<ToolSection kind="out" label={t("toolRender.output")} from="tail">
							<Output text={props.partial} variant="log" />
						</ToolSection>
					)}
					{renderer.Result && !outside && (
						<ToolSection
							kind="out"
							label={t("toolRender.output")}
							from={tailsOut(renderProps, isError) ? "tail" : "head"}
						>
							<TightDiff.Provider value={tight}>
								<renderer.Result {...renderProps} />
							</TightDiff.Provider>
						</ToolSection>
					)}
					{renderer.Input && folded !== null && (
						<FoldedInput text={folded} cardRef={cardRef}>
							<renderer.Input {...renderProps} full />
						</FoldedInput>
					)}
					{job && (
						<section
							className="tv-sec tv-sec--job"
							aria-label={t("toolRender.job.title", { id: job.id })}
						>
							<div className="tv-jobhead">
								<span className="tv-jobhead-label">
									{t("toolRender.job.title", { id: job.id })}
								</span>
								<span className={`tv-job tv-job--${job.status}`}>
									<span className="tv-job-dot" aria-hidden="true" />
									{t(`toolRender.job.${job.status}`)}
								</span>
								{job.onOpen && (
									<button
										type="button"
										className="tv-joblink"
										onClick={job.onOpen}
									>
										{t("toolRender.job.open")}
										<Chev />
									</button>
								)}
							</div>
							{jobOutput && (
								<Clip kind="out" from="tail">
									<pre className="tv-pre tv-scroll-x tv-jobout">
										{jobOutput}
									</pre>
								</Clip>
							)}
						</section>
					)}
				</div>
			)}
		</div>
	);
}

/**
 * bash 脚本里调用的工具命令（Core 19.1+ `details.toolCommands`）：每次执行是一张嵌套的真实工具卡
 * （真实渲染器、MCP 的 server / tool、意图、自己的成败），查阅用法（`--help`）合成一行。
 * Core 不单独记录每次调用的输出（写进了脚本 stdout，可能又经过管道），嵌套卡只按参数与 details 渲染，
 * 文本输出看外层的输出段。运行中最后一次调用视为仍在执行（同 TUI；Core 的部分结果不区分它是否已结束）。
 */
function ToolCommandsSection({
	commands,
	running,
	expandEpoch,
	host,
}: {
	commands: readonly ToolCommand[];
	running: boolean;
	expandEpoch: number | undefined;
	host: ToolRenderHost | undefined;
}): ReactNode {
	const { t } = useTranslation();
	const help = [
		...new Set(commands.filter((c) => c.mode === "help").map((c) => c.tool)),
	];
	const last = commands.length - 1;
	return (
		<section
			className="tv-sec tv-sec--calls"
			aria-label={t("toolRender.toolCommands.label")}
		>
			<Clip kind="out">
				<div className="tv-sec-body">
					{help.length > 0 && (
						<div className="tv-calls-help">
							<span>{t("toolRender.toolCommands.help")}</span>
							{help.map((tool) => {
								const mcp = mcpOrigin(tool, undefined);
								return (
									<code key={tool} className="tv-calls-helpname" title={tool}>
										{mcp ? `${mcp.server} / ${mcp.tool}` : tool}
									</code>
								);
							})}
						</div>
					)}
					{commands.map((c, i) => {
						if (c.mode !== "execute") return null;
						const live = running && i === last;
						const res: ToolResultLike = {
							content: [],
							details: c.inner,
							isError: c.exitCode !== 0,
						};
						return (
							<ToolView
								key={c.index}
								name={c.tool}
								commandIndex={c.index}
								args={c.args ?? {}}
								result={live ? undefined : res}
								running={live}
								partialResult={
									live ? { content: [], details: c.inner } : undefined
								}
								// 点开外面这张就看得到底，不用再点一次
								defaultOpen
								expandEpoch={expandEpoch}
								host={host}
							/>
						);
					})}
				</div>
			</Clip>
		</section>
	);
}

/** 收在卡片底部的参数原文：一行，点开看全文；复制的是原文，不是排过版的样子。 */
function FoldedInput({
	text,
	cardRef,
	children,
}: {
	text: string;
	cardRef: RefObject<HTMLDivElement | null>;
	children: ReactNode;
}): ReactNode {
	const { t } = useTranslation();
	const [open, setOpen] = useState(false);
	const foldKey = useId();
	const body = useExpand<HTMLDivElement>(open, cardRef, 6);
	return (
		<section className="tv-sec--folded" aria-label={t("toolRender.input")}>
			<div className="tv-folded-row">
				<button
					type="button"
					className="tv-folded"
					data-fold-key={foldKey}
					aria-expanded={open}
					onClick={() => setOpen(!open)}
				>
					<span className="tv-folded-chev" aria-hidden="true">
						<Chev />
					</span>
					{t("toolRender.edit.instructions")}
				</button>
				<CopyButton
					text={text}
					ariaLabel={t("toolRender.edit.copyInstructions")}
				/>
			</div>
			{body.shown && (
				<div ref={body.ref} className="tv-folded-body">
					<Clip kind="in">
						<div className="tv-sec-body">{children}</div>
					</Clip>
				</div>
			)}
		</section>
	);
}

/**
 * 运行中的展开体换成结果（指令换成 diff）时不变矮：贴底看着的时候，内容变矮会让上面的对话整体往下掉。
 * 运行中记着高度，换的那一刻设成最小高度；卡片收起后展开体卸载，下次打开按实际高度。
 */
function useHoldHeight(
	ref: RefObject<HTMLElement | null>,
	watching: boolean,
	swapped: boolean,
): void {
	const height = useRef(0);
	useLayoutEffect(() => {
		const el = ref.current;
		if (swapped && el && height.current > 0)
			el.style.minHeight = `${height.current}px`;
		height.current = 0;
	}, [ref, swapped]);
	useLayoutEffect(() => {
		const el = ref.current;
		if (!watching || !el) return;
		const measure = () => {
			height.current = el.offsetHeight;
		};
		measure();
		if (typeof ResizeObserver === "undefined") return;
		const ro = new ResizeObserver(measure);
		ro.observe(el);
		return () => ro.disconnect();
	}, [ref, watching]);
}

/**
 * 展开体的一段（输入 / 输出）：不写可见标题，只靠底色与分隔线区分；`label` 只给读屏器。
 * 内容渲染为空时整段由 CSS 隐去（`.tv-sec:has(> .tv-sec-body:empty)`），渲染器不必预判自己是否有内容。
 */
function ToolSection({
	kind,
	label,
	from,
	clip = true,
	children,
}: {
	/** 里面自己管限高时不再套一层 */
	clip?: boolean;
	kind: "in" | "out";
	label: string;
	/** 太长时先露开头还是结尾 */
	from?: "head" | "tail";
	children: ReactNode;
}): ReactNode {
	return (
		<section className={`tv-sec tv-sec--${kind}`} aria-label={label}>
			{clip ? (
				<Clip kind={kind} from={from}>
					<div className="tv-sec-body">{children}</div>
				</Clip>
			) : (
				<div className="tv-sec-body">{children}</div>
			)}
		</section>
	);
}
