/**
 * 输入坞里的待答卡片最多能有多高：页头以下、输入框以上还剩多少就给多少，写进 `--dock-room`（`max-h-dock-card`）。
 * 选项多、问题长时由卡片里的内容滚动，标题与底栏都留在屏幕里。
 *
 * 地方小（窗口矮、字大、键盘弹出）时在托盘上标 `data-tight`：常用语与读数先收起，让给卡片。只看窗口与字号来定，
 * 不看卡片自己多高，不会来回跳。
 */
import { type RefObject, useLayoutEffect } from "react";

const CARD = "[data-dock-card]";
/** 页头与卡片之间留的空 */
const GAP = 8;
/** 页头以下不到这么高（rem）算地方小 */
const TIGHT_REM = 36;
/** 每张卡至少要这么高（rem）；给不出时托盘整块滚（`data-cramped`），卡片先占满；连这一张都放不下就不限高（`data-flat`） */
const CARD_REM = 10;

/** 这一格的转录滚动容器：页头的高度写在它的 scroll-padding 里 */
function transcriptOf(tray: HTMLElement): HTMLElement | null {
	for (let el = tray.parentElement; el; el = el.parentElement) {
		const found = el.querySelector<HTMLElement>("[data-ask-keys]");
		if (found) return found;
	}
	return null;
}

export function useDockRoom(card: RefObject<HTMLElement | null>): void {
	useLayoutEffect(() => {
		const el = card.current;
		const tray = el?.closest<HTMLElement>(".glass-dock");
		if (!el || !tray) return;
		const measure = () => {
			// 每次现找：卡片可能先于转录挂载
			const view = transcriptOf(tray);
			const top =
				(view?.getBoundingClientRect().top ?? 0) +
				(view
					? Number.parseFloat(getComputedStyle(view).scrollPaddingTop) || 0
					: 0) +
				GAP;
			const room = tray.getBoundingClientRect().bottom - top;
			const rem = Number.parseFloat(
				getComputedStyle(document.documentElement).fontSize,
			);
			tray.toggleAttribute("data-tight", room < TIGHT_REM * rem);
			const cards = [...tray.querySelectorAll<HTMLElement>(CARD)];
			const taken = cards.reduce((sum, x) => sum + x.offsetHeight, 0);
			const body = tray.querySelector<HTMLElement>(":scope > .dock-body");
			// 整块滚时藏起来的部分
			const hidden = body ? body.scrollHeight - body.offsetHeight : 0;
			const rest = tray.offsetHeight + hidden - taken;
			const each = (room - rest) / Math.max(1, cards.length);
			const cramped = each < CARD_REM * rem;
			tray.toggleAttribute("data-cramped", cramped);
			tray.toggleAttribute("data-flat", room < CARD_REM * rem);
			tray.style.setProperty("--dock-view", `${Math.floor(room)}px`);
			el.style.setProperty(
				"--dock-room",
				`${Math.floor(cramped ? room : each)}px`,
			);
		};
		measure();
		// 等排好版再量：键盘让位（`--kb-inset`）在同一事件里写，观察回调里直接改高度会绕回自己
		let frame = 0;
		const later = () => {
			cancelAnimationFrame(frame);
			frame = requestAnimationFrame(measure);
		};
		window.addEventListener("resize", later);
		window.visualViewport?.addEventListener("resize", later);
		const ro =
			typeof ResizeObserver === "undefined" ? null : new ResizeObserver(later);
		ro?.observe(tray);
		return () => {
			cancelAnimationFrame(frame);
			window.removeEventListener("resize", later);
			window.visualViewport?.removeEventListener("resize", later);
			ro?.disconnect();
			// 还有别的卡时由它接着管
			if (tray.querySelectorAll(CARD).length > 1) return;
			tray.removeAttribute("data-tight");
			tray.removeAttribute("data-cramped");
			tray.removeAttribute("data-flat");
		};
	}, [card]);
}
