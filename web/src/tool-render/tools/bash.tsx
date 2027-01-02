/** `bash` — shell command execution: prompt line (or omp's Pseudo view), arg badges, output tail. */

import { type ReactNode, useState } from "react";
import { useTranslation } from "react-i18next";
import { asyncFrameOf } from "../../lib/async-jobs";
import { revealTerminal } from "../../state/terminals";
import { Clip } from "../Clip";
import { toolFacts } from "../facts";
import { commandHint, lensWindow, parseLens, testReadout } from "../lens";
import { type BashLens, LensOutput } from "../lens/LensView";
import {
	Badge,
	Badges,
	CommandLine,
	InvalidArg,
	ResultImages,
	ResultText,
} from "../parts";
import { say } from "../steps/say";
import type { ToolRenderer, ToolRenderProps, ToolResultLike } from "../types";
import {
	detailsRecord,
	display,
	isRecord,
	normalizeWs,
	num,
	resultTextOf,
	shortenPath,
	str,
	truncate,
} from "../util";
import {
	alignTimes,
	failuresOf,
	focusOf,
	PseudoView,
	pseudoOf,
	stepsOf,
} from "./pseudo";
import { toolCommandsOf } from "./xdev";

/** Values safe to show unquoted in a `NAME=value` shell prefix. */
const SHELL_SAFE = /^[\w@%+=:,./-]+$/;

/**
 * Footer appended by the bash tool when long output was spilled: `local://N.log` since Core 19,
 * `artifact://<id>` in older sessions.
 */
const RAW_OUTPUT_NOTICE = /\[raw output: ((?:local|artifact):\/\/[^\]\s]+)\]/;

function envPrefix(env: Record<string, unknown>): string {
	const parts: string[] = [];
	for (const k in env) {
		const v = display(env[k]);
		parts.push(`${k}=${SHELL_SAFE.test(v) ? v : JSON.stringify(v)}`);
	}
	return parts.join(" ");
}

/** `pty:true` 的调用在 orb 的终端里运行，agent 等用户作答：运行中提示并可打开 Terminal 面板。 */
function PtyBadge({ running }: { running?: boolean }): ReactNode {
	const { t } = useTranslation();
	if (!running) return <Badge tone="accent">pty</Badge>;
	return (
		<button
			type="button"
			className="tv-badge tv-badge--warn tv-agent-link"
			onClick={() => revealTerminal()}
		>
			{t("toolRender.terminal.awaitingInput")} ·{" "}
			{t("toolRender.terminal.openTerminal")}
		</button>
	);
}

function Summary({ args, result }: ToolRenderProps): ReactNode {
	const command = args.command === undefined ? "…" : str(args.command);
	// 开头换目录的那一截对看懂没帮助，先让出来
	const shown = command?.replace(/^(\s*cd [^;&|\n]+(?:;|&&|\n)\s*)+/, "");
	if (command === null) return <InvalidArg what="command" />;
	const text = truncate(normalizeWs(shown || command) || "…", 160);
	return result?.isError ? (
		<span className="tv-err-text">{text}</span>
	) : (
		<span>{text}</span>
	);
}

function Input({ args, result, partial, running }: ToolRenderProps): ReactNode {
	const { t } = useTranslation();
	const [view, setView] = useState<"pseudo" | "raw">("pseudo");
	const command = args.command === undefined ? "…" : str(args.command);
	const prefix = isRecord(args.env) ? envPrefix(args.env) : "";
	const cwd = str(args.cwd);
	const head = num(args.head);
	const tail = num(args.tail);
	const details = detailsRecord(result);
	const timeoutSeconds = num(args.timeout) ?? num(details?.timeoutSeconds);
	// 运行中读部分结果里的 pseudo（边跑边更新），结束后读最终结果的
	const pseudo = pseudoOf(detailsRecord(result ?? partial));
	const steps = pseudo ? stepsOf(pseudo.rows) : [];
	const focus = pseudo ? focusOf(pseudo, steps) : -1;
	const failed = failuresOf(steps);
	const showPseudo = pseudo !== null && view === "pseudo";
	const badges = (
		<Badges
			items={[
				cwd && <Badge>cwd={shortenPath(cwd)}</Badge>,
				timeoutSeconds !== null && <Badge>timeout={timeoutSeconds}s</Badge>,
				args.pty === true && <PtyBadge running={running} />,
				!asyncFrameOf(details) && args.async === true && (
					<Badge tone="accent">async</Badge>
				),
				head !== null && <Badge>head={head}</Badge>,
				tail !== null && <Badge>tail={tail}</Badge>,
			]}
		/>
	);
	return (
		<div className="tv-shell">
			{/* 视图切换在命令上面：命令限高、铺开、换一种看法时它都不动 */}
			{pseudo ? (
				<div className="tv-shellview-head">
					{badges}
					<fieldset
						className="tv-viewswitch"
						aria-label={t("toolRender.shellView.label")}
					>
						{(["pseudo", "raw"] as const).map((v) => (
							<button
								key={v}
								type="button"
								aria-pressed={view === v}
								onClick={() => setView(v)}
							>
								{t(`toolRender.shellView.${v}`)}
							</button>
						))}
					</fieldset>
				</div>
			) : (
				badges
			)}
			{/* 收着的那一行只是摘要（会被截断、压成一行），这里始终给出完整命令 */}
			{command === null ? (
				<InvalidArg what="command" />
			) : showPseudo ? (
				<Clip
					kind="in"
					from="focus"
					beat={`${focus}:${steps.length}`}
					folds={steps.some((x) => x.body.length > 0)}
					onWindow={alignTimes}
					note={failed > 1 ? say("stepsFailed", { count: failed }) : undefined}
				>
					<PseudoView
						pseudo={pseudo}
						steps={steps}
						focus={focus}
						onRaw={() => setView("raw")}
					/>
				</Clip>
			) : (
				<Clip kind="in" beat="raw">
					<CommandLine command={command} prefix={prefix} />
				</Clip>
			)}
		</div>
	);
}

/** 同一个结果对象只解析一次（读数与输出段共用）。 */
const LENS_CACHE = new WeakMap<ToolResultLike, BashLens | null>();

/** 命令透镜：按输出内容识别格式；认不出时 null（输出段退回原文）。 */
export function bashLens(
	args: Record<string, unknown>,
	result: ToolResultLike | undefined,
): BashLens | null {
	if (!result) return null;
	const cached = LENS_CACHE.get(result);
	if (cached !== undefined) return cached;
	const window = lensWindow(resultTextOf(result), {
		details: detailsRecord(result),
		head: num(args.head),
		tail: num(args.tail),
	});
	const lens = parseLens(window.text, commandHint(str(args.command)));
	const lensed = lens ? { lens, truncated: window.truncated } : null;
	LENS_CACHE.set(result, lensed);
	return lensed;
}

function Result(props: ToolRenderProps): ReactNode {
	const { args, result } = props;
	const details = detailsRecord(result);
	const timeoutSeconds = num(args.timeout) ?? num(details?.timeoutSeconds);
	const requestedTimeoutSeconds = num(details?.requestedTimeoutSeconds);
	const rawOutput = RAW_OUTPUT_NOTICE.exec(resultTextOf(result))?.[1] ?? null;

	const stats: string[] = [];
	if (
		requestedTimeoutSeconds !== null &&
		requestedTimeoutSeconds !== timeoutSeconds
	) {
		stats.push(`requested timeout ${requestedTimeoutSeconds}s clamped`);
	}
	if (rawOutput) stats.push(`raw output ${rawOutput}`);

	const lensed = bashLens(args, result);
	const facts = lensed && toolFacts(props);
	return (
		<>
			<ResultImages result={result} />
			{lensed && facts ? (
				<LensOutput
					lensed={lensed}
					result={result}
					cwd={str(args.cwd)}
					succeeded={facts.status === "ok" && facts.counts.exitCode === 0}
				/>
			) : (
				<ResultText result={result} maxLines={12} variant="log" />
			)}
			<Badges items={stats} />
		</>
	);
}

/**
 * 右侧读数：运行中等待终端输入；否则非零退出码、测试失败 / 通过数与耗时并列——失败时恰恰最需要测试计数，
 * 退出码不能把它挤掉（T08）。
 */
function Meta({ name, args, result, running }: ToolRenderProps): ReactNode {
	const { t } = useTranslation();
	// 收起的卡片头部显示意图而不是命令，「等待输入」必须放在读数里才一直看得见
	if (running && args.pty === true)
		return (
			<span className="tv-meta-warn">
				{t("toolRender.terminal.awaitingInput")}
			</span>
		);
	const details = detailsRecord(result);
	const exitCode = toolFacts({ name, args, result, running }).counts.exitCode;
	// 脚本里执行过的工具命令（嵌套卡片在展开体里）：收起时也看得出这段脚本调了几次工具
	const calls = toolCommandsOf(details).filter((c) => c.mode === "execute");
	const lensed = bashLens(args, result);
	const tests =
		lensed?.lens.kind === "tests"
			? testReadout(lensed.lens, lensed.truncated)
			: null;
	return (
		<>
			{calls.length > 0 && (
				<span title={[...new Set(calls.map((c) => c.tool))].join("\n")}>
					{t("toolRender.toolCommands.count", { count: calls.length })}
				</span>
			)}
			{exitCode !== undefined && exitCode !== 0 && (
				<span className="tv-meta-err">
					{t("toolRender.lens.exit", { code: exitCode })}
				</span>
			)}
			{tests && tests.failed > 0 && (
				<span className="tv-meta-err">
					{t("toolRender.meta.failed", { count: tests.failed })}
				</span>
			)}
			{tests && tests.passed > 0 && (
				<span className="tv-meta-ok">
					{t("toolRender.meta.passed", { count: tests.passed })}
				</span>
			)}
		</>
	);
}

export const bashRenderer: ToolRenderer = {
	Summary,
	Meta,
	Input,
	Result,
	clipsInput: true,
};
