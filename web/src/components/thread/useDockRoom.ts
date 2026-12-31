/**
 * 输入坞里的待答卡片最多能有多高：页头以下、输入框以上还剩多少就给多少，写进 `--dock-room`（`max-h-dock-card`）。
 * 选项多、问题长时由卡片里的内容滚动，标题与底栏都留在屏幕里。上面留一截对话，看得见、也有地方往上翻。
 *
 * 地方小（窗口矮、字大、键盘弹出）时在托盘上标 `data-tight`：常用语与读数先收起，让给卡片。只看窗口与字号来定，
 * 不看卡片自己多高，不会来回跳。整块滚下去时标 `data-scrolled`。
 */
import { type RefObject, useLayoutEffect } from "react";

const CARD = "[data-dock-card]";
/** 页头与卡片之间留的空 */
const GAP = 8;
/** 页头以下不到这么高（rem）算地方小 */
const TIGHT_REM = 36;
/** 只有一张卡时至少要这么高（rem）；给不出时托盘整块滚（`data-cramped`），卡片先占满；连这一张都放不下就不限高（`data-flat`） */
const CARD_REM = 10;
/**
 * 上面留给对话的高度（rem）。只有一张卡时先保住它 `ROOMY_REM`，剩下的才留；几张时每张至少 `SHARED_REM`，
 * 连同留给对话的凑不出来就整块滚
 */
const PEEK_REM = 5;
const ROOMY_REM = 16;
const SHARED_REM = 12;
/** 整块滚时下一张卡露出标题那一条（rem），看得出下面还有 */
const NEXT_REM = 2.5;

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
		// 每张卡各管各的标题栏；输入框里的询问面板不属于哪张卡，由第一张管
		const mine = (head: Element) =>
			(head.closest(CARD) ?? tray.querySelector(CARD)) === el;
		// 卡片快滚完、按钮那一栏叠上标题栏时，按钮下面才垫底
		const layer = () => {
			if (!tray.hasAttribute("data-scrolled")) return;
			for (const head of tray.querySelectorAll("[data-card-head]")) {
				const box = head.parentElement;
				if (!box || !mine(head)) continue;
				const foot = box.querySelector("[data-card-scroll] ~ *");
				box.toggleAttribute(
					"data-head-under",
					foot !== null &&
						foot.getBoundingClientRect().top <
							head.getBoundingClientRect().bottom,
				);
			}
		};
		// 内容缩回来时托盘可能还顶着限高、大小不变：连里面各节一起看
		let seen: Element[] = [];
		const measure = () => {
			// 每次现找：卡片可能先于转录挂载
			const talk = transcriptOf(tray);
			const body = tray.querySelector<HTMLElement>(":scope > .dock-body");
			const parts = [tray, ...(body?.children ?? [])];
			if (parts.length !== seen.length || parts.some((x, i) => x !== seen[i])) {
				ro?.disconnect();
				for (const x of parts) ro?.observe(x);
				seen = parts;
			}
			// 查找条打开时转录顶上多留一条
			if (talk) mo.observe(talk, { attributeFilter: ["style"] });
			else arrival.observe(document.body, { childList: true, subtree: true });
			if (body) mo.observe(body, { childList: true });
			// 收成胶囊或正在变形：托盘不是展开的大小，等它展开完再量
			if (tray.dataset.dock === "mini" || tray.hasAttribute("data-morphing"))
				return;
			const top =
				(talk?.getBoundingClientRect().top ?? 0) +
				(talk
					? Number.parseFloat(getComputedStyle(talk).scrollPaddingTop) || 0
					: 0) +
				GAP;
			const room = tray.getBoundingClientRect().bottom - top;
			const rem = Number.parseFloat(
				getComputedStyle(document.documentElement).fontSize,
			);
			tray.toggleAttribute("data-tight", room < TIGHT_REM * rem);
			const cards = [...tray.querySelectorAll<HTMLElement>(CARD)];
			const taken = cards.reduce((sum, x) => sum + x.offsetHeight, 0);
			// 整块滚时藏起来的部分
			const hidden = body ? body.scrollHeight - body.offsetHeight : 0;
			const rest = tray.offsetHeight + hidden - taken;
			const count = Math.max(1, cards.length);
			/** 保住卡片后还多出 `spare`：最多拿出多少给对话 */
			const peekOf = (spare: number) =>
				Math.min(PEEK_REM * rem, Math.max(0, spare));
			const left = room - rest;
			const each = (left - peekOf(left - ROOMY_REM * rem)) / count;
			// 回退时重答的卡不在 `.dock-body` 里，没有能整块滚的外层
			const least = count > 1 ? count * SHARED_REM + PEEK_REM : CARD_REM;
			const cramped = body !== null && left < least * rem;
			tray.toggleAttribute("data-cramped", cramped);
			tray.toggleAttribute("data-flat", cramped && room < CARD_REM * rem);
			const view = room - peekOf(room - ROOMY_REM * rem);
			tray.style.setProperty("--dock-view", `${Math.floor(view)}px`);
			// 只用富余的高度：字大又弹出键盘时，先保住这张的标题与按钮
			const next =
				count > 1
					? Math.min(NEXT_REM * rem, Math.max(0, view - SHARED_REM * rem))
					: 0;
			el.style.setProperty(
				"--dock-room",
				`${Math.floor(cramped ? view - next : each)}px`,
			);
			// 限高变了，按钮那一栏跟着挪
			layer();
		};
		// 等排好版再量：键盘让位（`--kb-inset`）在同一事件里写，观察回调里直接改高度会绕回自己
		let frame = 0;
		const later = () => {
			cancelAnimationFrame(frame);
			frame = requestAnimationFrame(measure);
		};
		const ro =
			typeof ResizeObserver === "undefined" ? null : new ResizeObserver(later);
		const mo = new MutationObserver(later);
		// 对话比卡片晚挂上：那时才知道页头多高，托盘自己不变大小，没有别的通知
		const arrival = new MutationObserver(() => {
			if (!transcriptOf(tray)) return;
			arrival.disconnect();
			later();
		});
		mo.observe(tray, { attributeFilter: ["data-dock", "data-morphing"] });
		measure();
		// 停在原处换了按钮（点「更多」）、换了一件，没有滚动事件
		const swaps = new MutationObserver(layer);
		swaps.observe(el, { childList: true, subtree: true });
		// 整块滚下去了：标题栏贴在上沿，要垫一层底
		const onScroll = (e: Event) => {
			const body = e.target as Element;
			if (body.parentElement !== tray) return;
			tray.toggleAttribute("data-scrolled", body.scrollTop > 0);
			layer();
		};
		// 标题栏贴住后会垫到指针底下，它自己不在滚动区里：外层滚到头了，就接着滚这张卡的内容
		const onWheel = (e: WheelEvent) => {
			const body = tray.querySelector<HTMLElement>(":scope > .dock-body");
			const head = (e.target as Element).closest("[data-card-head]");
			if (!body || !head || !mine(head) || e.ctrlKey) return;
			if (!tray.hasAttribute("data-scrolled")) return;
			const rest = body.scrollHeight - body.clientHeight - body.scrollTop;
			if (e.deltaY > 0 && rest <= 1)
				head.parentElement
					?.querySelector("[data-card-scroll]")
					?.scrollBy({ top: e.deltaY });
		};
		tray.addEventListener("scroll", onScroll, { capture: true, passive: true });
		tray.addEventListener("wheel", onWheel, { passive: true });
		window.addEventListener("resize", later);
		window.visualViewport?.addEventListener("resize", later);
		return () => {
			cancelAnimationFrame(frame);
			tray.removeEventListener("scroll", onScroll, { capture: true });
			tray.removeEventListener("wheel", onWheel);
			swaps.disconnect();
			window.removeEventListener("resize", later);
			window.visualViewport?.removeEventListener("resize", later);
			ro?.disconnect();
			mo.disconnect();
			arrival.disconnect();
			// 还有别的卡时由它接着管
			if (tray.querySelectorAll(CARD).length > 1) return;
			tray.removeAttribute("data-tight");
			tray.removeAttribute("data-cramped");
			tray.removeAttribute("data-flat");
			tray.removeAttribute("data-scrolled");
		};
	}, [card]);
}
