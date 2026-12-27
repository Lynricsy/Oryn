/**
 * 共享电脑的屏幕切换器（M45 D4）：Bot 的电脑里桌面画面下面的一排，每块屏一个选项——所属 Bot 的头像与名字
 * （`main` → 主 Bot；其余按屏幕 id 对 Bot 的 `shortId`，对不上时只显示屏幕 id）与状态
 * （运行中 / 已休眠 / 启动中 / 重启中 / 有人接管；画成点，字在悬停提示里）。主人可以切到任意一块屏观看或接管；切到已 park 的屏时由桌面连接唤醒它。
 * 页签语义（tablist，下面的桌面就是所选屏的面板）：Tab 进入当前选中的一项，左右方向键（Home / End）移动并选中。
 * 不做缩略图（计划 D4 的非目标）。
 */
import {
	type KeyboardEvent,
	type ReactNode,
	type RefObject,
	useEffect,
	useRef,
} from "react";
import { useTranslation } from "react-i18next";
import { type Bot, useBots } from "../../api/bot-queries";
import type { Orb } from "../../api/client";
import { PRIMARY_BOT_ID } from "../../lib/bots";
import { MAIN_SCREEN, type OrbScreen } from "../../lib/desktop-screens";
import { useBotName } from "../assistant/bot-name";
import { StatusDot, type Tone } from "../ui/data";
import { AssistantAvatar } from "../ui/IdentityAvatar";
import { Icon } from "../ui/icons";

/** 切换器上一块屏的状态。 */
export type ScreenStatus =
	| "running"
	| "parked"
	| "starting"
	| "restarting"
	| "user";

const STATUS_TONE: Record<ScreenStatus, Tone> = {
	running: "ok",
	parked: "neutral",
	starting: "warn",
	restarting: "warn",
	user: "accent",
};

/** 屏的状态：电脑没在运行时都算已休眠；运行中的屏有人接管时为「有人接管」。 */
export function screenStatus(orb: Orb, s: OrbScreen): ScreenStatus {
	if (orb.state !== "ready" || s.state === "parked") return "parked";
	if (s.state === "starting") return "starting";
	if (s.state === "failed") return "restarting";
	return s.desktop?.control?.userHeld ? "user" : "running";
}

/** 屏幕 id → 所属 Bot：`main` 是主 Bot，其余按 `shortId` 对；对不上时为 undefined。 */
function ownerOf(screen: string, bots: readonly Bot[]): string | undefined {
	if (screen === MAIN_SCREEN) return PRIMARY_BOT_ID;
	return bots.find((b) => b.shortId === screen)?.id;
}

function ScreenOption({
	screen,
	botId,
	status,
	selected,
	own,
	onSelect,
	onKeyDown,
	buttonRef,
}: {
	screen: string;
	botId: string | undefined;
	status: ScreenStatus;
	selected: boolean;
	/** 这是当前页面所属 Bot 的屏 */
	own: boolean;
	onSelect: () => void;
	onKeyDown: (e: KeyboardEvent<HTMLButtonElement>) => void;
	buttonRef: (el: HTMLButtonElement | null) => void;
}): ReactNode {
	const { t } = useTranslation();
	const botName = useBotName(botId ?? PRIMARY_BOT_ID, botId !== undefined);
	const name = botId ? botName : screen;
	const statusText = t(`assistantComputer.screens.status.${status}`);
	return (
		<button
			ref={buttonRef}
			type="button"
			role="tab"
			aria-selected={selected}
			tabIndex={selected ? 0 : -1}
			data-screen={screen}
			data-status={status}
			title={`${own ? t("assistantComputer.screens.ownTitle", { name }) : name} · ${statusText}`}
			onClick={onSelect}
			onKeyDown={onKeyDown}
			className={`inline-flex h-8 shrink-0 items-center gap-1.5 rounded-full border pr-2.5 pl-1.5 text-xs transition-colors duration-150 ${selected ? "border-border-strong bg-panel text-fg shadow-xs" : "border-transparent text-muted hover:bg-hover hover:text-fg"}`}
		>
			{botId ? (
				<AssistantAvatar botId={botId} size={18} shape="circle" />
			) : (
				<Icon name="monitor" size={14} className="shrink-0 text-faint" />
			)}
			<span className="max-w-32 truncate font-medium">{name}</span>
			<StatusDot
				tone={STATUS_TONE[status]}
				pulse={status === "starting" || status === "restarting"}
			/>
			<span className="sr-only">{statusText}</span>
		</button>
	);
}

export function ScreenSwitcher({
	orb,
	screens,
	value,
	own,
	onChange,
	refocus,
}: {
	orb: Orb;
	/** 要列出的屏（`main` 在前） */
	screens: readonly OrbScreen[];
	/** 当前显示的屏 */
	value: string;
	/** 页面所属 Bot 的屏（`AssistantComputer.screen`） */
	own: string;
	onChange: (screen: string) => void;
	/** 用方向键换屏时置真：换屏会重建这一排，挂上后把焦点放回选中的一项 */
	refocus: RefObject<boolean>;
}): ReactNode {
	const { t } = useTranslation();
	const bots = useBots().data?.bots ?? [];
	const buttons = useRef(new Map<string, HTMLButtonElement>());
	// biome-ignore lint/correctness/useExhaustiveDependencies: 只在挂上时
	useEffect(() => {
		if (refocus.current) buttons.current.get(value)?.focus();
		refocus.current = false;
	}, []);
	const move = (e: KeyboardEvent<HTMLButtonElement>, i: number) => {
		const n = screens.length;
		const next =
			e.key === "ArrowRight" || e.key === "ArrowDown"
				? (i + 1) % n
				: e.key === "ArrowLeft" || e.key === "ArrowUp"
					? (i - 1 + n) % n
					: e.key === "Home"
						? 0
						: e.key === "End"
							? n - 1
							: -1;
		const target = screens[next];
		if (!target) return;
		e.preventDefault();
		refocus.current = target.id !== value;
		onChange(target.id);
	};
	return (
		<div
			data-testid="screen-switcher"
			role="tablist"
			aria-label={t("assistantComputer.screens.label")}
			className="flex min-w-0 flex-1 items-center gap-1 overflow-x-auto [scrollbar-width:none]"
		>
			{screens.map((s, i) => (
				<ScreenOption
					key={s.id}
					screen={s.id}
					botId={ownerOf(s.id, bots)}
					status={screenStatus(orb, s)}
					selected={s.id === value}
					own={s.id === own}
					onSelect={() => onChange(s.id)}
					onKeyDown={(e) => move(e, i)}
					buttonRef={(el) => {
						if (el) buttons.current.set(s.id, el);
						else buttons.current.delete(s.id);
					}}
				/>
			))}
		</div>
	);
}
