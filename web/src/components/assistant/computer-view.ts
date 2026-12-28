/**
 * 右侧栏里开着的「它的电脑」：看哪块屏、有没有放大。
 *
 * - 打开的链接是 `?computer=1`（`full` 是放大，`screen` 是哪块屏）。右侧栏和对话并排时状态留在地址里，刷新和分享都还在；
 *   窄屏上右侧栏是盖住对话的一页，后退手势归它自己管（`useBackGuard`），打开后就把参数从地址里去掉。
 * - 去了没带参数的地址：同一个 Bot 时留着这一层、收回放大（人要看的是那一页），换了 Bot 就关掉。
 */
import { useLayoutEffect, useRef, useState } from "react";
import { useLocation, useNavigate } from "react-router";

export interface ComputerView {
	/** 看哪块屏；`null` 是这个 Bot 自己的 */
	screen: string | null;
	big: boolean;
}

const PARAM = "computer";
const SCREEN = "screen";
/** 地址是这里自己改的（放进或拿掉参数），不是去了别处：开着的和放大都照旧 */
const OWN = { computerOwn: true };
const isOwn = (state: unknown): boolean =>
	(state as Partial<typeof OWN> | null)?.computerOwn === true;

function readView(search: string): ComputerView | null {
	const p = new URLSearchParams(search);
	const v = p.get(PARAM);
	return v === null ? null : { screen: p.get(SCREEN), big: v === "full" };
}

export function useComputerView({
	botId,
	beside,
	onOpen,
}: {
	botId: string;
	/** 右侧栏和对话并排 */
	beside: boolean;
	/** 按链接打开时：把右侧栏露出来 */
	onOpen: () => void;
}): [ComputerView | null, (view: ComputerView | null) => void] {
	const location = useLocation();
	const navigate = useNavigate();
	const { key, pathname, search, hash } = location;
	const [view, setView] = useState(() => readView(search));
	const [seen, setSeen] = useState({ key, botId });
	if (seen.key !== key || seen.botId !== botId) {
		setSeen({ key, botId });
		if (seen.botId !== botId || !isOwn(location.state))
			setView(
				readView(search) ??
					(seen.botId === botId && view ? { ...view, big: false } : null),
			);
	}
	const open = useRef(onOpen);
	open.current = onOpen;
	const asked = readView(search) !== null;
	// biome-ignore lint/correctness/useExhaustiveDependencies: 同一个地址再点一次也要露出来
	useLayoutEffect(() => {
		if (asked) open.current();
	}, [asked, key]);
	useLayoutEffect(() => {
		const p = new URLSearchParams(search);
		if (p.has(PARAM)) {
			p.delete(PARAM);
			p.delete(SCREEN);
		}
		if (beside && view) {
			p.set(PARAM, view.big ? "full" : "1");
			if (view.screen) p.set(SCREEN, view.screen);
		}
		const next = p.toString();
		if (next === new URLSearchParams(search).toString()) return;
		navigate(
			{ pathname, search: next ? `?${next}` : "", hash },
			{ replace: true, state: OWN },
		);
	}, [beside, view, pathname, search, hash, navigate]);
	return [view, setView];
}
