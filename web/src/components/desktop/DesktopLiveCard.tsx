/**
 * 对话里的桌面实时预览卡：agent 正在操作线程 orb 的桌面时（{@link useAgentDesktop}），状态行上面多一行：左侧小缩略图，
 * 右侧「Agent 正在用电脑」；点整行（或键盘聚焦后回车）打开桌面：手机上是 Desktop 的全屏页（见 DesktopPanel），
 * 宽屏打开右侧面板的 Desktop 标签，中等宽度切到 Desktop 同级标签。
 * 桌面已经在旁边显示时调用方不渲染卡片（见 ThreadPage 的 desktopShown），收起面板或切走后卡片回来。
 * 手机往上翻历史、各节收起时看不到它，改由状态行写「正在用电脑」；同一件事只说一遍。
 *
 * 缩略图是一条只看的桌面连接（「适应」缩放、低画质，不发任何输入），占一个观看者名额（orbd 每屏 8 个）。
 * 卡片看得见、页面在前台时才连着；意外断开 3 秒后重连。
 */
import { type ReactNode, useEffect, useRef, useState } from "react";
import { useTranslation } from "react-i18next";
import type { Orb } from "../../api/client";
import { deriveDesktopControl } from "../../lib/desktop-ask";
import { MAIN_SCREEN } from "../../lib/desktop-screens";
import { uiStore } from "../../state/ui";
import { useOrbOf } from "../thread/ThreadHeader";
import { Icon } from "../ui/icons";
import { AWAY_MS, usePageAway } from "./page-away";
import { openDesktopSession } from "./session";

/** 缩略图的 JPEG 画质（noVNC qualityLevel 0–9）：几十像素高的预览用最低一档就够，省流量。 */
const THUMB_QUALITY = 1;
/** 意外断开后多久重连。 */
const RETRY_MS = 3000;

/** agent 正在操作的那台 orb（orbd 报 agentUsing：最近一分钟内经 CDP 发过浏览器命令或调用过 computer）。 */
export function useAgentDesktop(threadId: string): Orb | undefined {
	const orb = useOrbOf(threadId);
	return orb?.state === "ready" &&
		orb.desktop?.displayReady &&
		deriveDesktopControl(orb.desktop.control).agentUsing
		? orb
		: undefined;
}

export function DesktopLiveCard({
	threadId,
	paused,
}: {
	threadId: string;
	/** 卡片收起了或被别的标签盖住：断开连接 */
	paused: boolean;
}): ReactNode {
	const orb = useAgentDesktop(threadId);
	const away = usePageAway(AWAY_MS);
	return orb && <LiveCard orbId={orb.id} live={!paused && !away} />;
}

function LiveCard({ orbId, live }: { orbId: string; live: boolean }) {
	const { t } = useTranslation();
	const rootRef = useRef<HTMLDivElement>(null);
	const screenRef = useRef<HTMLDivElement>(null);
	/** 露在屏幕上：给提问卡让位、回退时整块收起都算没露 */
	const [seen, setSeen] = useState(true);
	const [shown, setShown] = useState(false);
	const [nonce, setNonce] = useState(0);

	useEffect(() => {
		const el = rootRef.current;
		if (!el || typeof IntersectionObserver === "undefined") return;
		const io = new IntersectionObserver((list) =>
			setSeen(list.at(-1)?.isIntersecting ?? true),
		);
		io.observe(el);
		return () => io.disconnect();
	}, []);

	// biome-ignore lint/correctness/useExhaustiveDependencies: nonce 变化（意外断开后重连）时重建连接
	useEffect(() => {
		const el = screenRef.current;
		if (!live || !seen || !el) return;
		let timer: ReturnType<typeof setTimeout> | undefined;
		const s = openDesktopSession(
			el,
			orbId,
			{
				onStatus: (st) => {
					setShown(st === "connected");
					if (st === "closed")
						timer = setTimeout(() => setNonce((n) => n + 1), RETRY_MS);
				},
				onClipboard: () => {},
			},
			MAIN_SCREEN,
			THUMB_QUALITY,
		);
		s.setViewOnly(true);
		s.setScale("fit");
		s.setFocusOnClick(false);
		return () => {
			clearTimeout(timer);
			s.close();
			setShown(false);
		};
	}, [orbId, live, seen, nonce]);

	return (
		<div
			ref={rootRef}
			data-testid="desktop-live-card"
			data-dock-desktop=""
			data-state={shown ? "connected" : "connecting"}
			className="relative flex items-center gap-3 px-3 py-2"
		>
			{/* 缩略图不接收输入：点击与触摸都落到下面盖满整行的按钮上 */}
			<div
				aria-hidden
				className="pointer-events-none relative h-12 w-[77px] shrink-0 overflow-hidden rounded-md border border-border bg-panel"
			>
				<div ref={screenRef} className="absolute inset-0" />
				{!shown && (
					<div className="absolute inset-0 grid place-items-center">
						<Icon name="monitor" size={16} className="text-faint" />
					</div>
				)}
			</div>
			<Icon name="robot" size={14} className="-mr-1.5 shrink-0 text-muted" />
			<p className="min-w-0 flex-1 truncate font-medium text-fg text-sm">
				{t("deskPanel.live.title")}
			</p>
			<Icon name="chevronRight" size={14} className="shrink-0 text-faint" />
			<button
				type="button"
				aria-label={t("deskPanel.live.open")}
				className="absolute inset-0 rounded-[inherit] hover:bg-hover/40"
				onClick={() => uiStore.getState().openPanel("desktop")}
			/>
		</div>
	);
}
