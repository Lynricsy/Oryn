/**
 * 输入框上方的撤回结果（T28）：打码时，没有遮住的那份已经交给 agent、没能确定撤回的消息。结果由服务端给出并保存，刷新、换设备都在，
 * 主人看过才收起。确定撤回的不在这里：它们去掉图后重新发送，对话里有说明。没有遮住的文件还留在环境的磁盘上时也列出来，删掉后自动消失。
 */
import { type ReactNode, useEffect } from "react";
import { useTranslation } from "react-i18next";
import { refetchComposerDraft } from "../../state/composer-sync";
import { showToast } from "../../state/toasts";
import {
	dismissRecall,
	useRecalls,
	type WithheldRecall,
} from "../../state/withheld";
import { Icon } from "../ui/icons";
import { describeError, Spinner } from "../ui/primitives";

const TITLE = {
	pending: "composer.recall.pending",
	read: "composer.recall.read",
	unknown: "composer.recall.unknown",
	copy: "composer.recall.copy",
} as const;

const HINT = {
	pending: "composer.recall.pendingHint",
	read: "composer.recall.readHint",
	unknown: "composer.recall.unknownHint",
	copy: "composer.recall.copyHint",
} as const;

/** 有了结果、主人看过可以收起；还在撤回、还没删掉的要等它自己消失。 */
const settled = (r: WithheldRecall) =>
	r.status === "read" || r.status === "unknown";

export function RecallNotices({ threadId }: { threadId: string }): ReactNode {
	const { t } = useTranslation();
	const recalls = useRecalls(threadId);
	const pending = recalls.some((r) => !settled(r));
	// 有结果时服务端会推送；登记的应答可能晚于那次推送才到，把界面盖回「正在撤回」，所以等的时候也自己问
	useEffect(() => {
		if (!pending) return;
		const timer = setInterval(() => refetchComposerDraft(threadId), 3000);
		return () => clearInterval(timer);
	}, [pending, threadId]);
	if (recalls.length === 0) return null;
	const dismiss = (r: WithheldRecall) =>
		void dismissRecall(threadId, r.key).catch((e: unknown) =>
			showToast({ tone: "err", text: describeError(e, t) }),
		);
	return (
		<ul className="space-y-2 px-3 pt-3" data-testid="recall-notices">
			{recalls.map((r) => (
				<li
					key={r.key}
					className="rounded-lg border border-border bg-panel py-1.5 pr-1.5 pl-3 shadow-xs"
				>
					<p
						role="status"
						className="flex items-center gap-1.5 font-medium text-xs leading-5"
					>
						{r.status === "pending" ? (
							<Spinner size={12} />
						) : (
							<Icon
								name="alert"
								size={13}
								aria-hidden
								className="shrink-0 text-warn-ink"
							/>
						)}
						{t(TITLE[r.status], {
							agent: r.subagentId
								? t("composer.recall.subagent", { id: r.subagentId })
								: t("composer.recall.main"),
						})}
					</p>
					<p className="text-2xs text-faint leading-4">{t(HINT[r.status])}</p>
					<p className="line-clamp-2 break-words text-xs leading-5">
						{r.message || (r.status !== "copy" && t("composer.recall.noText"))}
						{r.images.length > 0 && (
							<span
								className={`inline-flex items-center gap-1 text-muted ${r.status === "copy" ? "" : "ml-1.5"}`}
							>
								<Icon name="attach" size={12} aria-hidden />
								{r.images.join(t("attachments.nameSep"))}
							</span>
						)}
					</p>
					{settled(r) && (
						<div className="flex justify-end">
							<button
								type="button"
								className="inline-flex h-6 shrink-0 items-center rounded-md px-2 text-muted text-xs transition-colors hover:bg-hover hover:text-fg pointer-coarse:h-9"
								onClick={() => dismiss(r)}
							>
								{t("composer.recall.dismiss")}
							</button>
						</div>
					)}
				</li>
			))}
		</ul>
	);
}
