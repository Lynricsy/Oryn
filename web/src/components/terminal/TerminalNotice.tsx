/**
 * 当前终端不在线时的提示条：进程退出 / 被终止，或随 agent（Core）重启结束（`lost`）。
 * `lost` 时给「在此目录新开终端」：只按会话信息里的工作目录开一个新 shell，绝不重跑上一条命令。
 */
import type { ReactNode } from "react";
import { useTranslation } from "react-i18next";
import { type TerminalEntry, terminalHub } from "../../state/terminals";
import { Callout } from "../ui/data";
import { Button } from "../ui/primitives";

export function TerminalNotice({
	threadId,
	terminalId,
	entry,
}: {
	threadId: string;
	terminalId: string;
	entry: TerminalEntry;
}): ReactNode {
	const { t } = useTranslation();
	if (entry.status === "live") return null;
	const lost = entry.status === "lost";
	const text = lost
		? t("terminal.lost")
		: entry.info.exitCode === undefined
			? t("terminal.killed")
			: t("terminal.exited", { code: entry.info.exitCode });
	return (
		<div data-testid="terminal-notice" className="shrink-0 px-2 pt-2">
			<Callout
				tone={lost ? "err" : "neutral"}
				icon={lost ? "alert" : "info"}
				actions={
					<>
						{/* 只在原目录开一个新 shell，不重跑上一条命令 */}
						{lost && (
							<Button
								size="sm"
								variant="secondary"
								icon="terminal"
								className="-my-1"
								title={entry.info.cwd}
								onClick={() =>
									void terminalHub.newShell(threadId, entry.info.cwd)
								}
							>
								{t("terminal.reopenHere")}
							</Button>
						)}
						<Button
							size="sm"
							variant="ghost"
							className="-my-1"
							onClick={() => void terminalHub.close(threadId, terminalId)}
						>
							{t("terminal.dismiss")}
						</Button>
					</>
				}
			>
				{text}
			</Callout>
		</div>
	);
}
