/**
 * 从「等你的」里点「去桌面上操作」：直接露出桌面和那张登录卡，不用先到对话再点一次。
 *
 * 线程用 `?desktop=1`，读到就从地址里去掉：之后开着哪一页归面板自己管，窄屏上返回先回到对话，再返回才回来处。
 * 请求已经结束、桌面打不开的，停在对话里并说一声，不落到一块没头没尾的桌面上。
 * Bot 的电脑本来就有地址（`?computer=1`，见 `components/assistant/computer-view`），多带一个 `ask=1`，同样在请求已经结束时说一声。
 */
import { useLayoutEffect, useState } from "react";
import { useTranslation } from "react-i18next";
import { useLocation, useNavigate } from "react-router";
import { DESKTOP_PARAM } from "../../lib/bots";
import { deriveDesktopControl, parseDesktopAsk } from "../../lib/desktop-ask";
import { useThread } from "../../state/stores";
import { showToast } from "../../state/toasts";
import { uiStore } from "../../state/ui";
import { useOrbOf } from "./ThreadHeader";

/** 请求已经答掉、取消，或 agent 停了 */
export function useAskEndedToast(): () => void {
	const { t } = useTranslation();
	return () =>
		showToast({
			id: "desk-ask-ended",
			text: t("attention.ask.deskEnded"),
		});
}

/** 线程页用；`enabled` 为假的（协调对话）没有桌面，只把参数去掉。 */
export function useDeskEntry(threadId: string, enabled: boolean): void {
	const { t } = useTranslation();
	const { pathname, search, hash, state } = useLocation();
	const navigate = useNavigate();
	const ended = useAskEndedToast();
	/** 要露出桌面的线程；定下来就清掉，之后的变化不再牵动面板 */
	const [due, setDue] = useState<string | null>(null);
	useLayoutEffect(() => {
		const p = new URLSearchParams(search);
		if (!p.has(DESKTOP_PARAM)) return;
		p.delete(DESKTOP_PARAM);
		if (enabled) setDue(threadId);
		navigate(
			{ pathname, search: p.size > 0 ? `?${p}` : "", hash },
			{ replace: true, state },
		);
	}, [threadId, enabled, pathname, search, hash, state, navigate]);

	const orb = useOrbOf(threadId);
	const asking =
		orb?.state === "ready" &&
		deriveDesktopControl(orb.desktop?.control).ask !== undefined;
	const loaded = useThread(threadId, (s) => s.snapshotReceived);
	const pending = useThread(threadId, (s) =>
		s.pendingUi.some(
			(r) =>
				r.method === "select" && parseDesktopAsk(r.title, r.options) !== null,
		),
	);
	const orbId = useThread(threadId, (s) => s.thread?.orbId);
	// biome-ignore lint/correctness/useExhaustiveDependencies: 提示的写法每次渲染都是新的，只看数据
	useLayoutEffect(() => {
		if (due !== threadId) return;
		if (!asking) {
			if (!loaded) return;
			if (!pending) {
				setDue(null);
				ended();
				return;
			}
			if (orbId && !orb) return;
			if (!orb?.desktop || orb.state === "deleted") {
				setDue(null);
				showToast({
					id: "desk-ask-ended",
					text: t(
						orb && orb.state !== "deleted"
							? "deskPanel.unsupported"
							: "deskPanel.orbGone",
					),
				});
				return;
			}
		}
		setDue(null);
		uiStore.getState().openPanel("desktop");
	}, [due, threadId, asking, loaded, pending, orbId, orb]);
}
