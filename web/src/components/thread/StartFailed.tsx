import { type ReactNode, useState } from "react";
import { useTranslation } from "react-i18next";
import type { Orb } from "../../api/client";
import { lostReasonKey } from "../../lib/env-banner";
import { threadFailureText } from "../../lib/thread-failure";
import { useThread } from "../../state/stores";
import { Icon } from "../ui/icons";
import { OrbEmblem } from "../ui/OrbEmblem";
import { Button, Dialog } from "../ui/primitives";
import { StartFix } from "./StartFix";

/**
 * orb 没能启动：大字说出了什么事、一句原因，下面重试（给哪个按钮见 `StartFix`）；
 * 「日志」看服务端给的原文。信息栏里另有「机器」点开规格与环境；文件、终端、Portal 的内容都要机器在跑，那里也放它。
 */
export function StartFailed({
	threadId,
	orb,
	opened,
	onOpen,
	children,
}: {
	threadId: string;
	orb: Orb;
	opened?: boolean;
	/** 给了才有「机器」 */
	onOpen?: () => void;
	/** 换 orb、内存紧张等提示行 */
	children?: ReactNode;
}): ReactNode {
	const { t } = useTranslation();
	const [log, setLog] = useState(false);
	const thread = useThread(threadId, (s) => s.thread?.error);
	const raw = orb.failureReason ?? "";
	const lost = lostReasonKey(raw);
	const why =
		(thread?.kind === "orb_failed" && threadFailureText(t, thread)) ||
		(lost ? t(lost, { detail: "" }) : raw.split("\n")[0]);
	return (
		<section
			data-testid="info-start-failed"
			className="rounded-lg bg-err/8 p-3.5"
		>
			<div className="flex gap-3">
				<OrbEmblem
					state="failed"
					size={52}
					cpu={[]}
					label={t("orbState.failed")}
					className="-ml-1 shrink-0"
				/>
				<div className="min-w-0 flex-1">
					<h3 className="font-semibold text-xl leading-7 tracking-tight">
						{t("panel.startFailed")}
					</h3>
					<p className="m-0 mt-0.5 text-muted text-sm leading-5 [overflow-wrap:anywhere]">
						{why || t("env.noReason")}
					</p>
					<div className="mt-3 flex flex-wrap items-center gap-2">
						<StartFix
							threadId={threadId}
							orb={orb}
							variant="accent"
							icon="refresh"
						/>
						{raw && (
							<Button variant="ghost" onClick={() => setLog(true)}>
								{t("env.log")}
							</Button>
						)}
						{onOpen && (
							<Button
								variant="ghost"
								title={orb.id}
								aria-haspopup="true"
								aria-expanded={opened}
								data-testid="info-machine-open"
								className="-mr-2 ml-auto"
								onClick={onOpen}
							>
								{t("panel.machine")}
								<Icon
									name="chevronRight"
									size={12}
									aria-hidden
									className="text-faint"
								/>
							</Button>
						)}
					</div>
					{children && <div className="mt-1.5 -mb-1.5">{children}</div>}
				</div>
			</div>
			{log && (
				<Dialog
					open
					title={t("panel.startFailed")}
					onClose={() => setLog(false)}
				>
					<pre className="m-0 whitespace-pre-wrap font-mono text-xs leading-5 [overflow-wrap:anywhere]">
						{raw}
					</pre>
				</Dialog>
			)}
		</section>
	);
}
