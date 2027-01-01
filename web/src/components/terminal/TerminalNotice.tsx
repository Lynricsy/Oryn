/**
 * 当前终端已经结束时画面下方的一条：怎么结束的，和「新终端」。
 * 新终端开在同一个工作目录里，绝不重跑上一条命令。占自己的位置，不盖住最后几行输出。
 */
import type { ReactNode } from "react";
import { useTranslation } from "react-i18next";
import { type TerminalEntry, terminalHub } from "../../state/terminals";
import { Button } from "../ui/primitives";
import { terminalTitle } from "./terminal-title";

export function TerminalNotice({
	threadId,
	entry,
}: {
	threadId: string;
	entry: TerminalEntry;
}): ReactNode {
	const { t } = useTranslation();
	if (entry.status === "live") return null;
	const { exitCode: code, cwd } = entry.info;
	const name = terminalTitle(entry.info);
	const how =
		entry.status === "lost"
			? "lost"
			: // 137 = 被 SIGKILL 结束（内存不够时也是它）
				code === undefined || code === 137
				? "killed"
				: code === 0
					? "ended"
					: "exited";
	return (
		<div
			data-testid="terminal-notice"
			role="status"
			data-from="below"
			className="rail-drop mx-2.5 mb-2.5 flex shrink-0 items-center gap-3 rounded-lg bg-panel py-2 pr-2 pl-3.5 shadow-sm ring-1 ring-border"
		>
			<div className="min-w-0 flex-1">
				<p className="m-0 truncate font-medium text-fg text-sm" title={name}>
					{t(`terminal.${how}`, { name })}
				</p>
				{entry.status === "exited" && Boolean(code) && (
					<p className="m-0 text-muted text-xs tabular-nums">
						{t("terminal.exitCode", { code })}
					</p>
				)}
			</div>
			<Button
				variant={how === "ended" ? "soft" : "accent"}
				icon="plus"
				title={cwd}
				className="shrink-0 pointer-coarse:h-10"
				onClick={() => void terminalHub.newShell(threadId, cwd)}
			>
				{t("terminal.newShell")}
			</Button>
		</div>
	);
}
