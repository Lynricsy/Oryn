/**
 * 右侧栏正开着桌面、那张请求卡就在旁边时，输入坞里的同一件收成一行：写要做什么，点一下焦点跳到右边那张卡。
 * 「不要把密码发到聊天里」留在这一行，因为下面就是输入框。
 */
import { createContext, type ReactNode, useContext } from "react";
import { useTranslation } from "react-i18next";
import { deriveDesktopControl } from "../../lib/desktop-ask";
import { motionAllowed } from "../../lib/motion";
import { Icon } from "../ui/icons";
import { useOrbOf } from "./ThreadHeader";

/** 桌面面板和对话并排露着。 */
export const DeskBesideContext = createContext(false);

/** 右边确实画着这一件：面板并排露着，而且环境报上来的正是这条请求。 */
export function useDeskAskBeside(threadId: string, reqId: string): boolean {
	const beside = useContext(DeskBesideContext);
	const orb = useOrbOf(threadId);
	return (
		beside &&
		orb?.state === "ready" &&
		deriveDesktopControl(orb.desktop?.control).ask?.requestId === reqId
	);
}

/** 焦点落到右边那张卡现在该按的按钮上，卡片亮一圈。 */
function showDeskAsk(reqId: string): void {
	const card = document.querySelector<HTMLElement>(
		`[data-desk-ask="${CSS.escape(reqId)}"]`,
	);
	if (!card) return;
	card.scrollIntoView({ block: "nearest" });
	card.querySelector("button")?.focus({ preventScroll: true });
	if (motionAllowed())
		card.animate(
			[
				{ boxShadow: "0 0 0 3px var(--accent)" },
				{ boxShadow: "0 0 0 3px transparent" },
			],
			{ duration: 700, easing: "ease-out" },
		);
}

export function DeskAskLine({
	reqId,
	reason,
}: {
	reqId: string;
	reason: string;
}): ReactNode {
	const { t } = useTranslation();
	return (
		<div className="@container min-w-0 flex-1">
			<button
				type="button"
				data-testid="desktop-ask-line"
				title={reason}
				onClick={() => showDeskAsk(reqId)}
				className="rail-drop flex min-h-11 w-full items-center gap-2.5 px-4 py-2 text-left transition-colors duration-150 hover:bg-hover focus-visible:outline-2 focus-visible:outline-accent focus-visible:-outline-offset-2 active:bg-active"
			>
				<span className="grid h-5 w-5 shrink-0 place-items-center rounded-md bg-accent-soft text-accent">
					<Icon name="monitor" size={12} weight="fill" aria-hidden />
				</span>
				<span className="flex min-w-0 flex-1 flex-col @lg:flex-row @lg:items-baseline @lg:gap-3">
					<span className="min-w-0 truncate font-medium text-fg text-sm @lg:flex-1">
						{reason}
					</span>
					<span className="min-w-0 text-muted text-xs @lg:shrink-0">
						{t("deskPanel.control.askHintShort")}
					</span>
				</span>
				<Icon
					name="chevronRight"
					size={14}
					aria-hidden
					className="shrink-0 text-faint"
				/>
			</button>
		</div>
	);
}
