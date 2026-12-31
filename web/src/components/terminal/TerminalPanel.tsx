/**
 * Terminal 标签（计划 M3 2.5）：子标签（标题、状态点、关闭）、「新终端」+ 当前终端的 xterm 视图。
 * 挂载即「可见」：开启 `term.watch` 并经 list + snapshot 同步；卸载即关闭。
 * orb 停着时显示遮罩 +「唤醒」（box 的启停只在 Boxes 页，给去那里的入口）；没启动起来时是信息栏那张红卡；进程退出 / agent 重启导致会话终止时保留画面并提示。
 */
import { type ReactNode, useEffect, useMemo, useRef, useState } from "react";
import { useTranslation } from "react-i18next";
import { useBoxOfOrb } from "../../api/box-queries";
import { focusKeys } from "../../lib/roving";
import { revealSelectedTab } from "../../lib/tab-strip";
import { useCoarsePointer } from "../../lib/viewport";
import {
	type TerminalEntry,
	terminalHub,
	useTerminals,
} from "../../state/terminals";
import { BoxStartLink } from "../boxes/BoxStartLink";
import { StartFailed } from "../thread/StartFailed";
import { useOrbOf } from "../thread/ThreadHeader";
import { Callout, StatusDot, type Tone } from "../ui/data";
import { Icon } from "../ui/icons";
import { OrbBead } from "../ui/OrbBead";
import {
	Button,
	EmptyState,
	ErrorText,
	Spinner,
	tabClass,
} from "../ui/primitives";
import { TerminalKeyBar } from "./TerminalKeyBar";
import { TerminalNotice } from "./TerminalNotice";
import { TerminalView } from "./TerminalView";
import { terminalLabels } from "./terminal-title";
import { createXterm } from "./xterm";

terminalHub.setTermFactory(createXterm);

const TRANSIENT_ORB_STATES: Record<string, true> = {
	requested: true,
	spawning: true,
	connecting: true,
	setting_up: true,
	resuming: true,
	waking: true,
	freezing: true,
	stopping: true,
	deleting: true,
};

/** 状态珠自带动画（旋转弧 / 霜脉冲）的状态：不再叠 Spinner。 */
const BEAD_ANIMATED: Record<string, true> = {
	requested: true,
	spawning: true,
	connecting: true,
	setting_up: true,
	resuming: true,
	waking: true,
	freezing: true,
};

/** 标签上的状态点：等待输入→琥珀脉冲，运行→绿，失联、被终止或非零退出→红，其余→中性。 */
function tabTone(entry: TerminalEntry): { tone: Tone; pulse?: boolean } {
	if (entry.attention) return { tone: "warn", pulse: true };
	if (entry.status === "live") return { tone: "ok" };
	if (entry.status === "lost" || entry.info.exitCode !== 0)
		return { tone: "err" };
	return { tone: "neutral" };
}

function Offline({ threadId }: { threadId: string }) {
	const { t } = useTranslation();
	const orb = useOrbOf(threadId);
	const boxOff = orb?.box === true && orb.state === "stopped";
	const box = useBoxOfOrb(boxOff ? orb.id : undefined);
	const [busy, setBusy] = useState(false);
	const [error, setError] = useState<unknown>(null);
	const wake = async () => {
		setBusy(true);
		setError(null);
		try {
			await terminalHub.wake(threadId);
		} catch (err) {
			setError(err);
			setBusy(false);
		}
	};
	const state = orb?.state ?? "deleted";
	if (orb && state === "failed")
		return (
			<div
				data-testid="terminal-offline"
				className="absolute inset-0 z-10 overflow-y-auto bg-panel/85 p-2.5 backdrop-blur-sm"
			>
				<StartFailed threadId={threadId} orb={orb} />
			</div>
		);
	let body: ReactNode;
	const transient = TRANSIENT_ORB_STATES[state] === true;
	const beadAnimated = BEAD_ANIMATED[state] === true;
	if (!orb || state === "deleted") {
		body = <p className="text-muted text-sm">{t("terminal.orbGone")}</p>;
	} else if (busy || transient) {
		// 状态珠自带动画的过渡态不再叠 Spinner
		body = (
			<p className="flex items-center gap-2 text-muted text-sm">
				{!beadAnimated && <Spinner size={12} />}
				{t("terminal.orbStarting", { state: t(`orbState.${state}`) })}
			</p>
		);
	} else if (state === "ready") {
		body = (
			<p className="flex items-center gap-2 text-muted text-sm">
				<Spinner size={12} />
				{t("terminal.agentStarting")}
			</p>
		);
	} else {
		body = (
			<>
				<p className="font-medium text-fg text-sm">
					{t(boxOff ? "boxes.off" : "terminal.offline")}
				</p>
				{boxOff ? (
					<BoxStartLink box={box} />
				) : (
					<Button variant="accent" icon="play" onClick={() => void wake()}>
						{t("terminal.wake")}
					</Button>
				)}
			</>
		);
	}
	return (
		<div
			data-testid="terminal-offline"
			className="absolute inset-0 z-10 flex flex-col items-center justify-center gap-3 bg-panel/85 p-6 text-center backdrop-blur-sm"
		>
			{orb && state !== "deleted" ? (
				<OrbBead state={state} size={40} />
			) : (
				<span className="grid h-11 w-11 place-items-center rounded-full bg-inset">
					<Icon name="terminal" size={20} className="text-faint" />
				</span>
			)}
			{body}
			<ErrorText error={error} />
		</div>
	);
}

export default function TerminalPanel({
	threadId,
}: {
	threadId: string;
}): ReactNode {
	const { t } = useTranslation();
	const order = useTerminals(threadId, (s) => s.order);
	const terminals = useTerminals(threadId, (s) => s.terminals);
	const titles = useTerminals(threadId, (s) => s.titles);
	const labels = useMemo(
		() => terminalLabels({ order, terminals, titles }),
		[order, terminals, titles],
	);
	const activeId = useTerminals(threadId, (s) => s.activeId);
	const offline = useTerminals(threadId, (s) => s.offline);
	const syncing = useTerminals(threadId, (s) => s.syncing);
	const error = useTerminals(threadId, (s) => s.error);
	const coarse = useCoarsePointer();

	useEffect(() => {
		terminalHub.setVisible(threadId, true);
		return () => terminalHub.setVisible(threadId, false);
	}, [threadId]);

	// 选中的标签连它的关闭按钮一起留在看得见的地方：新建、切换之外，名字变长、面板变窄时也要重新滚；只滚标签区自己
	const tabsRef = useRef<HTMLDivElement>(null);
	const activeLabel = activeId ? labels[activeId] : undefined;
	useEffect(() => {
		const strip = tabsRef.current;
		if (!activeId || !activeLabel || !strip) return;
		const reveal = () => revealSelectedTab(strip);
		reveal();
		if (typeof ResizeObserver === "undefined") return;
		const ro = new ResizeObserver(reveal);
		ro.observe(strip);
		return () => ro.disconnect();
	}, [activeId, activeLabel]);

	const active = activeId ? terminals[activeId] : undefined;

	return (
		<div
			data-testid="terminal-panel"
			className="flex h-full min-h-0 flex-col bg-panel"
			style={{
				paddingBottom: "max(var(--safe-bottom), var(--kb-inset))",
			}}
		>
			{/* 标签多了只在标签区内横向滚动；「新建终端」钉在右侧，不随标签被挤出可视区 */}
			<div
				hidden={order.length === 0}
				className="flex shrink-0 items-center gap-1 border-border border-b px-2.5 py-1.5"
			>
				<div
					ref={tabsRef}
					role="tablist"
					onKeyDown={focusKeys}
					aria-label={t("terminal.title")}
					className="focus-inset flex min-w-0 items-center gap-0.5 overflow-x-auto [scrollbar-width:none]"
				>
					{order.map((id) => {
						const e = terminals[id];
						if (!e) return null;
						const selected = id === activeId;
						const dot = tabTone(e);
						return (
							<div
								key={id}
								className={`group flex max-w-full shrink-0 items-center rounded-md pointer-coarse:min-h-10 transition-colors duration-150 ${selected ? "bg-hover" : "hover:bg-hover/60"}`}
							>
								<button
									type="button"
									role="tab"
									aria-selected={selected}
									data-terminal-tab={id}
									title={`${titles[id] || labels[id]} · ${t(`terminal.kind.${e.info.kind}`)}${e.attention ? ` · ${t("terminal.needsInput")}` : ""}`}
									className={`${tabClass(selected)} min-w-0 pointer-coarse:h-10`}
									onClick={() => terminalHub.activate(threadId, id)}
								>
									<StatusDot tone={dot.tone} pulse={dot.pulse} />
									<span className="max-w-36 truncate">{labels[id]}</span>
								</button>
								<button
									type="button"
									aria-label={t("terminal.close")}
									title={t("terminal.close")}
									className={`tap relative -ml-1.5 mr-1 inline-flex h-5 w-5 shrink-0 items-center justify-center rounded text-faint transition-opacity hover:bg-active hover:text-fg ${selected ? "" : "opacity-0 focus-visible:opacity-100 group-hover:opacity-100 pointer-coarse:hidden"}`}
									onClick={() => void terminalHub.close(threadId, id)}
								>
									<Icon name="close" size={11} />
								</button>
							</div>
						);
					})}
				</div>
				{syncing && (
					<span className="ml-auto shrink-0 px-1 text-faint">
						<Spinner size={12} />
					</span>
				)}
				{/* 当前终端结束后，下面那条里有「新终端」，这里就不再摆一个 */}
				{active?.status === "live" && (
					<Button
						variant="ghost"
						size="sm"
						icon="plus"
						className={`shrink-0 text-fg! pointer-coarse:h-10 ${syncing ? "" : "ml-auto"}`}
						disabled={offline}
						onClick={() => void terminalHub.newShell(threadId)}
					>
						{t("terminal.newShell")}
					</Button>
				)}
			</div>
			{error && !offline && (
				<div className="shrink-0 px-2 pt-2">
					<Callout tone="err">
						{t("terminal.syncFailed", { message: error })}
					</Callout>
				</div>
			)}
			<div className="relative flex min-h-0 flex-1 flex-col">
				{active && activeId ? (
					<div className="flex min-h-0 flex-1 flex-col bg-inset">
						<div className="min-h-0 flex-1 overflow-hidden p-2.5 pr-1">
							<TerminalView
								key={activeId}
								threadId={threadId}
								terminalId={activeId}
								autoFocus={!coarse}
							/>
						</div>
						<TerminalNotice threadId={threadId} entry={active} />
					</div>
				) : (
					!offline &&
					(syncing ? (
						<div className="flex h-full items-center justify-center gap-2 text-faint text-sm">
							<Spinner />
							{t("terminal.opening")}
						</div>
					) : (
						<div className="flex h-full items-center justify-center">
							<EmptyState
								icon="terminal"
								title={t("terminal.empty")}
								action={
									<Button
										variant="accent"
										icon="plus"
										onClick={() => void terminalHub.newShell(threadId)}
									>
										{t("terminal.newShell")}
									</Button>
								}
							/>
						</div>
					))
				)}
				{offline && <Offline threadId={threadId} />}
			</div>
			{coarse && active?.status === "live" && activeId && (
				<TerminalKeyBar threadId={threadId} terminalId={activeId} />
			)}
		</div>
	);
}
