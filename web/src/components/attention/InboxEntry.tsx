/**
 * 收件箱那一行（搜索框下的固定行）：左边进收件箱；右边写几件在等你、是谁在等，点开就答。没有等你的时右边整个不出现。
 * 两个目标并排不重叠，触屏上都是 44 高。做完没看的与出错的不算，在收件箱里分节看。
 */
import type { ReactNode } from "react";
import { useTranslation } from "react-i18next";
import { NavLink } from "react-router";
import { cardId } from "../../lib/inbox";
import { closeOnCompact, NAV_ROW } from "../layout/pane-parts";
import { Icon } from "../ui/icons";
import { AskFace, useWhoKeys } from "./ask-who";
import { openQuickAnswer } from "./QuickAnswerOverlay";
import { useWaitingQueue } from "./waiting-queue";

const FACES = 3;

export function InboxEntry(): ReactNode {
	const { t } = useTranslation();
	const queue = useWaitingQueue();
	const keys = useWhoKeys(queue);
	// 等得最久的排前面，同一个人只出现一次
	const faces = queue
		.filter((_, i) => keys.indexOf(keys[i] ?? "") === i)
		.slice(0, FACES);
	const you = queue.length;
	return (
		<div className="flex min-w-0 items-stretch">
			<NavLink
				to="/inbox"
				data-testid="inbox-entry"
				onClick={closeOnCompact}
				className={(s) =>
					`${NAV_ROW(s)} min-w-0 flex-1 active:bg-[var(--sb-sel)] pointer-coarse:h-11`
				}
			>
				<Icon
					name="tray"
					size={14}
					aria-hidden
					className="shrink-0 text-muted"
				/>
				<span className="min-w-0 flex-1 truncate">{t("inbox.title")}</span>
			</NavLink>
			{you > 0 && (
				<button
					type="button"
					data-testid="inbox-waiting"
					aria-haspopup="dialog"
					aria-label={t("attention.quick.open", { count: you })}
					onClick={() => {
						closeOnCompact();
						openQuickAnswer();
					}}
					className="group flex shrink-0 items-center pr-1 pl-1.5 outline-none pointer-coarse:min-h-11 pointer-coarse:pl-2"
				>
					<span className="flex h-6 items-center gap-1.5 rounded-full bg-panel pr-2.5 pl-[3px] font-medium text-accent-ink text-xs tabular-nums shadow-xs ring-1 ring-accent/20 transition-[background-color,box-shadow,scale] duration-150 group-hover:bg-accent-soft group-hover:ring-accent/50 group-focus-visible:ring-2 group-focus-visible:ring-accent group-active:scale-[0.96] group-active:bg-accent/20 pointer-coarse:h-[30px] pointer-coarse:pr-3 pointer-coarse:pl-1.5">
						<span aria-hidden className="flex -space-x-[3px]">
							{faces.map((e) => (
								<span
									key={cardId(e)}
									className="grid place-items-center overflow-hidden rounded-full bg-panel ring-[1.5px] ring-[var(--panel)]"
								>
									<AskFace entry={e} size={18} />
								</span>
							))}
						</span>
						{you > 999
							? t("attention.many")
							: t("inbox.waiting", { count: you })}
					</span>
				</button>
			)}
		</div>
	);
}
