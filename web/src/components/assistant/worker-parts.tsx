/**
 * 一条线程的几块内容：最近回复、改过的文件、最近几步，和底部的追加输入框。右侧栏里点开的一层（`WorkerLayer`）用它们拼成；
 * 每块自己不带外壳，别处要就地看一条线程时按需取用。调用方负责订阅线程（`useWorkerSubscription`）。
 */
import {
	type KeyboardEvent,
	lazy,
	type ReactNode,
	Suspense,
	useEffect,
	useMemo,
	useRef,
	useState,
} from "react";
import { useTranslation } from "react-i18next";
import { isSendKey } from "../../lib/composer";
import { useImeComposition } from "../../lib/ime";
import { SWAP_HOLD_TIMEOUT_MS } from "../../lib/orb-swap";
import { runFileLines } from "../../lib/run-changes";
import { useBreakpoint } from "../../lib/viewport";
import { OmpCommandError, realtime } from "../../realtime/socket";
import {
	dismissViewAwaits,
	isThreadBusy,
	promptFrame,
} from "../../state/actions";
import { useKeptDraft, useKeptSend } from "../../state/kept-drafts";
import {
	agentQueryable,
	getThreadStore,
	indexStore,
	useThread,
} from "../../state/stores";
import { showToast } from "../../state/toasts";
import type { TranscriptHistory } from "../../state/transcript";
import type { RunReviewSel } from "../../state/ui";
import { useRecordedChanges } from "../changes/turn-snapshot";
import { composerInputClass, SendKey } from "../composer/ComposerParts";
import { useGrowingInput } from "../composer/useGrowingInput";
import { Markdown } from "../markdown/Markdown";
import { RAIL_LINK, RAIL_ROW, RailFold, RailSection } from "../rail/parts";
import { recentSteps, StepRow } from "../rail/steps";
import { FileTypeIcon } from "../ui/FileTypeIcon";
import { Dialog, describeError } from "../ui/primitives";
import { Skeleton } from "../ui/QueryState";
import { workerTitle } from "./WorkerRow";
import "../../tool-render/tool-render.css";

const RunReview = lazy(() => import("../changes/RunReview"));

/** 改过的文件先列几个。 */
const FILES = 6;

/** 占位里的一条，高度取它代替的那行字。 */
export function Bar({ w, h = 11 }: { w: string; h?: number }): ReactNode {
	return (
		<span
			className="skeleton block rounded-xs"
			style={{ width: w, height: h }}
		/>
	);
}

const REPLY_BARS = ["96%", "88%", "54%"];
const STEP_BARS = ["62%", "48%", "70%"];

/** 内容还没读到时的占位：最近回复和过程的形状。 */
export function WorkerPlaceholder(): ReactNode {
	return (
		<div aria-hidden data-testid="worker-placeholder" className="mt-4 px-4">
			<div className="flex h-7 items-center">
				<Bar w="52px" />
			</div>
			{REPLY_BARS.map((w) => (
				<div key={w} className="flex h-[23px] items-center">
					<Bar w={w} />
				</div>
			))}
			<div className="mt-4 flex h-7 items-center">
				<Bar w="28px" />
			</div>
			{STEP_BARS.map((w) => (
				<div key={w} className="flex h-7 items-center gap-2.5">
					<span className="skeleton mx-[3px] h-3.5 w-3.5 rounded-full" />
					<Bar w={w} />
				</div>
			))}
		</div>
	);
}

/** 它最近说的一段话，整段都在，不折叠；还没说过时不画。 */
export function WorkerReply({ text }: { text: string }): ReactNode {
	const { t } = useTranslation();
	if (!text) return null;
	return (
		<RailSection title={t("rail.thread.reply")} testId="worker-reply">
			<div className="px-2 text-fg [&_.md]:text-sm! [&_.md]:leading-relaxed!">
				<Markdown text={text} />
			</div>
		</RailSection>
	);
}

export function WorkerFiles({
	threadId,
	title,
}: {
	threadId: string;
	/** 线程标题，作改动弹窗的标题 */
	title: string;
}): ReactNode {
	const { t } = useTranslation();
	const review = useRecordedChanges(threadId);
	const { files } = review.run;
	const lines = useMemo(() => files.map(runFileLines), [files]);
	// 只读到最近一段对话时，更早改过的不在里面，不能当成总数
	const partial = useThread(threadId, (s) => s.windowStart > 0);
	const [all, setAll] = useState(false);
	const [picked, setPicked] = useState<{
		file: string;
		review: RunReviewSel;
	} | null>(null);
	if (files.length === 0) return null;
	const shown =
		all || files.length <= FILES + 1 ? files : files.slice(0, FILES);
	return (
		<RailSection
			title={t(partial ? "rail.thread.recentFiles" : "rail.thread.files", {
				count: files.length,
			})}
			testId="worker-files"
		>
			<ul className="m-0 list-none p-0">
				{shown.map((f, i) => {
					const slash = f.path.lastIndexOf("/");
					const n = lines[i];
					return (
						<li key={f.path}>
							<button
								type="button"
								className={`${RAIL_ROW} pointer-coarse:min-h-10 hover:bg-hover`}
								title={f.path}
								onClick={() => setPicked({ file: f.path, review })}
							>
								<FileTypeIcon name={f.path} size={16} />
								<span className="flex min-w-0 flex-1 text-[13px]">
									<span className="min-w-0 truncate text-faint">
										{f.path.slice(0, slash + 1)}
									</span>
									<span className="max-w-full shrink-0 truncate text-fg">
										{f.path.slice(slash + 1)}
									</span>
								</span>
								{n && (
									<span className="shrink-0 text-xs tabular-nums">
										<span className="text-ok">+{n.add}</span>{" "}
										<span className={n.del > 0 ? "text-err" : "text-faint"}>
											−{n.del}
										</span>
									</span>
								)}
							</button>
						</li>
					);
				})}
			</ul>
			{shown.length < files.length && (
				<button
					type="button"
					className={`${RAIL_LINK} mt-1 ml-1`}
					onClick={() => setAll(true)}
				>
					{t("rail.thread.allFiles", { count: files.length })}
				</button>
			)}
			{picked && (
				<Dialog open size="xl" title={title} onClose={() => setPicked(null)}>
					<div className="h-[min(70dvh,40rem)] overflow-hidden rounded-lg border border-border">
						<Suspense
							fallback={
								<div className="p-3">
									<Skeleton variant="rows" count={5} />
								</div>
							}
						>
							<RunReview
								threadId={threadId}
								review={picked.review}
								title={t("runReview.recorded")}
								initialFile={picked.file}
								openFile={null}
							/>
						</Suspense>
					</div>
				</Dialog>
			)}
		</RailSection>
	);
}

// ---------------------------------------------------------------- 过程

export function WorkerSteps({
	threadId,
	history,
	failed,
}: {
	threadId: string;
	history: TranscriptHistory;
	/** 线程已经出错停下：没有结果的那一步不再算在跑 */
	failed: boolean;
}): ReactNode {
	const { t } = useTranslation();
	const liveTools = useThread(threadId, (s) => s.liveTools);
	const order = useThread(threadId, (s) => s.liveToolOrder);
	const steps = useMemo(
		() => recentSteps(history, liveTools, order),
		[history, liveTools, order],
	);
	if (steps.length === 0) return null;
	return (
		<RailFold
			title={t("rail.thread.steps")}
			count={undefined}
			initial
			testId="worker-steps"
		>
			<ul className="m-0 list-none px-2 py-0">
				{steps.map((s) => (
					<StepRow key={s.id} step={s} failed={failed} />
				))}
			</ul>
		</RailFold>
	);
}

// ---------------------------------------------------------------- 追加指示

/** 一条指示的去向：没有 `error` = 还在等结果。 */
interface Outgoing {
	error?: unknown;
}

/** 正挂着的输入框，按线程。 */
const inputs = new Map<string, HTMLElement>();

/** 主人此刻看得到这条线程的输入框（没返回，侧栏也没收起）。 */
export function isInView(threadId: string): boolean {
	const el = inputs.get(threadId);
	return el !== undefined && el.closest("[inert], [hidden]") === null;
}

export function WorkerAppend({
	threadId,
	onSent,
	onSending,
	placeholder,
	inline = false,
}: {
	threadId: string;
	onSent: (text: string) => void;
	/** 开始发是 true，没发出去是 false */
	onSending?: (on: boolean) => void;
	/** 缺省是「追加一句」 */
	placeholder?: string;
	/** 放在内容中间，不是贴在底边的一条 */
	inline?: boolean;
}): ReactNode {
	const { t } = useTranslation();
	const key = `worker:${threadId}`;
	const [text, setText] = useKeptDraft(key, "");
	// 与草稿放在一起：等结果时返回了，没发出去的原因再进来还看得到；会话结束时一并清掉
	const [outgoing, setOutgoing] = useKeptDraft<Outgoing | null>(
		`worker-send:${threadId}`,
		null,
	);
	const error = outgoing?.error;
	const ref = useRef<HTMLTextAreaElement>(null);
	const ime = useImeComposition();
	const [sending, sendDraft] = useKeptSend(key, ref, ime.isComposing);
	useGrowingInput(ref, text, false);
	useEffect(() => {
		const el = ref.current;
		if (!el) return;
		inputs.set(threadId, el);
		return () => {
			if (inputs.get(threadId) === el) inputs.delete(threadId);
		};
	}, [threadId]);
	// 宽屏的侧栏外层不为软键盘留底，自己让；窄屏外层已经让过
	const ownInset = useBreakpoint() === "expanded";
	// 环境没有了、也没有可恢复的备份：只能看
	const dead = useThread(
		threadId,
		(s) => s.snapshotReceived && !s.thread?.orbId && !s.thread?.workspace,
	);
	const asleep = useThread(threadId, (s) => !agentQueryable(s));
	const message = text.trim();
	const send = () => {
		if (!message || dead) return;
		void sendDraft(async () => {
			const s = getThreadStore(threadId).getState();
			const mine: Outgoing = {};
			setOutgoing(mine);
			onSending?.(true);
			/** 记下结果；会话已经结束（记录清掉了）时返回假。 */
			const settle = (next: Outgoing | null) => {
				let kept = false;
				setOutgoing((now) => {
					kept = now === mine;
					return kept ? next : now;
				});
				return kept;
			};
			const tell = (e: unknown) => {
				const thread =
					indexStore.getState().threads[threadId] ??
					getThreadStore(threadId).getState().thread;
				const reason = describeError(e, t);
				showToast({
					text: thread ? `${workerTitle(thread, t)} · ${reason}` : reason,
					tone: "err",
				});
			};
			// 直接打字就是不按卡片回答：挂起的视图调用先结束，消息随后送达（同线程输入框）
			dismissViewAwaits(threadId);
			try {
				await realtime.cmd(
					threadId,
					promptFrame(
						isThreadBusy(s) && !s.thread?.workspace ? "steer" : "prompt",
						message,
						[],
					),
					// 环境还没就绪时服务端先存下、就绪后送出，等多久都不算失败
					agentQueryable(s) ? undefined : SWAP_HOLD_TIMEOUT_MS,
				);
			} catch (e) {
				onSending?.(false);
				// 服务端已把它退回线程的输入框：这里不再留一份
				if (e instanceof OmpCommandError && e.code === "send_returned") {
					if (settle(null)) tell(e);
					return true;
				}
				if (settle({ error: e }) && !isInView(threadId)) tell(e);
				return false;
			}
			settle(null);
			onSent(message);
			return true;
		});
	};
	const onKeyDown = (e: KeyboardEvent<HTMLTextAreaElement>) => {
		if (ime.shouldIgnoreKeyDown(e) || !isSendKey(e.nativeEvent)) return;
		e.preventDefault();
		send();
	};
	return (
		<div
			className={
				inline
					? "shrink-0"
					: `shrink-0 border-border border-t px-3 pt-2.5 ${ownInset ? "pb-[max(var(--safe-bottom),calc(var(--kb-inset)+0.625rem))]" : "pb-2.5"}`
			}
		>
			{error !== undefined && (
				<p
					role="alert"
					className="m-0 px-1 pb-2 text-err text-xs [overflow-wrap:anywhere]"
				>
					{describeError(error, t)}
				</p>
			)}
			{sending && asleep && (
				<p role="status" className="m-0 px-1 pb-2 text-muted text-xs">
					{t("rail.thread.held")}
				</p>
			)}
			<div className="flex items-end rounded-lg border border-border bg-panel p-1.5 transition-colors duration-150 focus-within:border-accent/60">
				<textarea
					ref={ref}
					rows={1}
					data-draft-kept=""
					value={text}
					disabled={dead}
					aria-label={placeholder ?? t("rail.thread.append")}
					placeholder={
						dead
							? t("rail.thread.dead")
							: (placeholder ?? t("rail.thread.append"))
					}
					className={`${composerInputClass(false, "px-1.5 py-1.5", "min-h-8")} disabled:cursor-not-allowed`}
					onChange={(e) => {
						setText(e.target.value);
						// 改了内容，上次没发出去的原因就过时了；还在等结果的留着
						setOutgoing((now) => (now?.error === undefined ? now : null));
					}}
					onKeyDown={onKeyDown}
					onCompositionStart={ime.onCompositionStart}
					onCompositionEnd={ime.onCompositionEnd}
					onBlur={ime.onBlur}
				/>
				<SendKey
					label={t("common.send")}
					disabled={!message || dead || sending}
					waiting={sending}
					onClick={send}
				/>
			</div>
		</div>
	);
}
