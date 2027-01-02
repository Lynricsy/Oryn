/**
 * 手机侧栏的 iOS 原生底栏（`lib/native-tab-bar.ts`）：量好网页底栏的视口矩形，连同四项、选中项、深浅、强调色与角标整份交给
 * 控制器（`setSpec`，内容变了才真正发）。原生浮在 WebView 之上，看得见时网页底栏透明并对读屏与 Tab 隐藏，但仍可命中
 * （遮挡探测靠它）；被菜单、弹层盖住时原生让位、网页底栏顶上。原生点击经 `host.onTabBar` 回来；卸载时撤掉原生栏。
 */
import { type RefObject, useEffect, useLayoutEffect, useState } from "react";
import { host, type NativeTabBarSpec } from "../../../lib/host";
import { toHexColor } from "../../../lib/host-chrome";
import {
	buildTabBarSpec,
	hasNativeTabBar,
	nativeTabBar,
	useNativeTabBarShown,
} from "../../../lib/native-tab-bar";
import { SECTION_ORDER, type SectionId } from "../../../lib/sections";
import { followPlacement } from "../../../lib/viewport";
import type { useSectionTabs } from "../SectionTabBar";

type Frame = NativeTabBarSpec["frame"];

/** 保留两位小数：亚像素抖动不算矩形变了。 */
const round2 = (v: number) => Math.round(v * 100) / 100;

/** 返回原生底栏此刻是否看得见（网页底栏要让位）。`slot` 是网页底栏，`ink` 是强调色的隐藏探针。 */
export function useNativeTabBar(
	slotRef: RefObject<HTMLElement | null>,
	inkRef: RefObject<HTMLElement | null>,
	{
		enabled,
		selected,
		onTap,
		tabs: { labels, assistantUnread, waiting, conn, connTone },
	}: {
		/** 手机横过来时底栏竖在左边，由网页画 */
		enabled: boolean;
		selected: SectionId;
		onTap: (key: SectionId) => void;
		tabs: ReturnType<typeof useSectionTabs>;
	},
): boolean {
	// 浏览器与 Android 没有原生底栏，不读布局、取色或订阅尺寸变化。
	const on = enabled && hasNativeTabBar;
	const shown = useNativeTabBarShown();
	const [frame, setFrame] = useState<Frame | null>(null);
	const [paint, setPaint] = useState<{
		dark: boolean;
		accent: string | null;
	} | null>(null);

	// 胶囊矩形：侧栏层不随卡片移动，与开合无关；位置或尺寸变了就重量（安全区可能晚到），值没变不 set
	useLayoutEffect(() => {
		const el = slotRef.current;
		if (!on || !el) return;
		const measure = () => {
			const r = el.getBoundingClientRect();
			const next = {
				x: round2(r.left),
				y: round2(r.top),
				width: round2(r.width),
				height: round2(r.height),
			};
			setFrame((prev) =>
				prev &&
				prev.x === next.x &&
				prev.y === next.y &&
				prev.width === next.width &&
				prev.height === next.height
					? prev
					: next,
			);
		};
		return followPlacement(el, measure);
	}, [on, slotRef]);

	// 深浅与强调色：跟随 <html> 的属性（主题、强调色变量）与系统明暗。强调色读不带过渡的隐藏探针，
	// 不读选中按钮（它有 150ms 颜色过渡，换主题的那一刻读到的是旧色）
	useLayoutEffect(() => {
		if (!on) return;
		const root = document.documentElement;
		const read = () => {
			const dark = root.dataset.theme === "dark";
			const ink = inkRef.current;
			const accent = ink ? toHexColor(getComputedStyle(ink).color) : null;
			setPaint((p) =>
				p && p.dark === dark && p.accent === accent ? p : { dark, accent },
			);
		};
		read();
		const mo = new MutationObserver(read);
		mo.observe(root, {
			attributes: true,
			attributeFilter: ["data-theme", "data-accent", "class"],
		});
		const mq = window.matchMedia?.("(prefers-color-scheme: dark)");
		mq?.addEventListener("change", read);
		return () => {
			mo.disconnect();
			mq?.removeEventListener("change", read);
		};
	}, [on, inkRef]);

	useEffect(() => {
		if (!on || !frame || !paint || frame.width <= 0 || frame.height <= 0)
			return;
		nativeTabBar.setSpec(
			buildTabBarSpec({
				labels,
				selected,
				frame,
				dark: paint.dark,
				accent: paint.accent,
				assistant: { image: null, glyph: null, unread: assistantUnread },
				waiting,
				conn: conn === "open" ? null : connTone,
			}),
		);
	}, [
		on,
		frame,
		paint,
		labels,
		selected,
		assistantUnread,
		waiting,
		conn,
		connTone,
	]);

	// 离开手机布局、壳的加载 / 错误页：撤掉原生栏
	useEffect(() => (on ? () => nativeTabBar.setSpec(null) : undefined), [on]);

	// 原生点击：与网页按钮同一调用
	useEffect(
		() =>
			on
				? host.onTabBar((id) => {
						const s = SECTION_ORDER.find((k) => k === id);
						if (s) onTap(s);
					})
				: undefined,
		[on, onTap],
	);

	return on && shown;
}
