/**
 * 输入框上方：还没送出的消息有几条、是什么，以及取回它们。冷启动、唤醒途中没有回合在跑，这里就是「停止」；停下当前回合之后
 * 还排着的也在这里看得到，来得及拦下。
 */
import type { ReactNode } from "react";
import { useTranslation } from "react-i18next";
import { startFailed } from "../../lib/env-banner";
import { useThread } from "../../state/stores";
import { returnWaiting, useReturning, useWaiting } from "../../state/waiting";
import { Icon } from "../ui/icons";
import { Spinner } from "../ui/primitives";

const SHOWN = 3;

export function WaitingBar({ threadId }: { threadId: string }): ReactNode {
	const { t } = useTranslation();
	const waiting = useWaiting(threadId);
	const returning = useReturning(threadId);
	const failed = useThread(threadId, (s) => startFailed(s.thread));
	const lost = useThread(
		threadId,
		(s) => s.thread?.error?.cause === "machine_lost",
	);
	if (waiting.length === 0) return null;
	return (
		<div className="px-3 pt-3" data-testid="waiting-bar">
			<div className="flex items-start gap-2 rounded-lg border border-border bg-panel py-1.5 pr-1.5 pl-3 shadow-xs">
				<Icon
					name="hourglass"
					size={13}
					aria-hidden
					className="mt-1 shrink-0 text-muted"
				/>
				<div className="min-w-0 flex-1">
					<p role="status" className="font-medium text-xs leading-5">
						{t(
							lost ? "waiting.lost" : failed ? "waiting.kept" : "waiting.title",
							{ count: waiting.length },
						)}
					</p>
					<ul>
						{waiting.slice(0, SHOWN).map((m) => (
							<li key={m.key} className="truncate text-muted text-xs leading-5">
								{m.dispatched && `${t("waiting.dispatched")} `}
								{m.text || t("waiting.noText")}
							</li>
						))}
					</ul>
					{waiting.length > SHOWN && (
						<p className="text-2xs text-faint leading-4">
							{t("waiting.more", { count: waiting.length - SHOWN })}
						</p>
					)}
				</div>
				<button
					type="button"
					className="inline-flex h-7 shrink-0 items-center gap-1.5 rounded-md px-2 text-muted text-xs transition-colors hover:bg-hover hover:text-fg disabled:opacity-60 pointer-coarse:h-11 pointer-coarse:px-3"
					disabled={returning}
					aria-busy={returning}
					onClick={() => void returnWaiting(threadId)}
				>
					{returning && <Spinner size={11} />}
					{t(returning ? "waiting.returning" : "waiting.return")}
				</button>
			</div>
		</div>
	);
}
