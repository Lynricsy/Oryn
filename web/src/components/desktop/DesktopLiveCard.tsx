/**
 * 对话里的桌面实时预览卡（触屏）：agent 正在操作线程 orb 的桌面时（控制状态 agent，且 orbd 报 agentUsing：
 * 最近一分钟内经 CDP 发过浏览器命令或调用过 computer），输入坞里多一行：左侧小缩略图，
 * 右侧「Agent 正在用电脑」与提示；点整行打开桌面（触屏上就是 Desktop 的全屏页，见 DesktopPanel）。
 *
 * 缩略图是一条只看的桌面连接（「适应」缩放、低画质，不发任何输入），占一个观看者名额（orbd 每屏 8 个）。
 * 只在 agent 操作中（`control.state == agent`）、orb ready、桌面就绪、卡片没被收起、页面在前台时连着；条件一消失就断开。
 * 意外断开 3 秒后重连。桌面已经在面板里显示时由调用方不渲染卡片（不再多占一个名额）。
 */
import { type ReactNode, useEffect, useRef, useState } from "react";
import { useTranslation } from "react-i18next";
import { deriveDesktopControl } from "../../lib/desktop-ask";
import { MAIN_SCREEN } from "../../lib/desktop-screens";
import { useCoarsePointer } from "../../lib/viewport";
import { uiStore } from "../../state/ui";
import { useOrbOf } from "../thread/ThreadHeader";
import { Icon } from "../ui/icons";
import { AWAY_MS, usePageAway } from "./page-away";
import { openDesktopSession } from "./session";

/** 缩略图的 JPEG 画质（noVNC qualityLevel 0–9）：几十像素高的预览用最低一档就够，省流量。 */
const THUMB_QUALITY = 1;
/** 意外断开后多久重连。 */
const RETRY_MS = 3000;

export function DesktopLiveCard({
	threadId,
	paused,
}: {
	threadId: string;
	/** 卡片所在的输入坞收成了胶囊：卡片不可见，断开连接 */
	paused: boolean;
}): ReactNode {
	const orb = useOrbOf(threadId);
	const coarse = useCoarsePointer();
	const away = usePageAway(AWAY_MS);
	const desktop = orb?.desktop;
	if (
		!coarse ||
		!orb ||
		orb.state !== "ready" ||
		!desktop?.displayReady ||
		deriveDesktopControl(desktop.control).state !== "agent" ||
		!desktop.control?.agentUsing
	)
		return null;
	return <LiveCard orbId={orb.id} live={!paused && !away} />;
}

function LiveCard({ orbId, live }: { orbId: string; live: boolean }) {
	const { t } = useTranslation();
	const screenRef = useRef<HTMLDivElement>(null);
	const [shown, setShown] = useState(false);
	const [nonce, setNonce] = useState(0);

	// biome-ignore lint/correctness/useExhaustiveDependencies: nonce 变化（意外断开后重连）时重建连接
	useEffect(() => {
		const el = screenRef.current;
		if (!live || !el) return;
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
	}, [orbId, live, nonce]);

	return (
		<div
			data-testid="desktop-live-card"
			data-state={shown ? "connected" : "connecting"}
			className="relative flex items-center gap-3 px-3 py-2"
		>
			{/* 缩略图不接收输入：触摸都落到下面盖满整行的按钮上 */}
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
			<div className="min-w-0 flex-1">
				<p className="flex items-center gap-1.5 font-medium text-fg text-sm">
					<Icon name="robot" size={14} className="shrink-0 text-muted" />
					<span className="truncate">{t("deskPanel.live.title")}</span>
				</p>
				<p className="truncate text-muted text-xs">
					{t("deskPanel.live.hint")}
				</p>
			</div>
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
