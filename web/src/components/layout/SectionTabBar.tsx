/**
 * 底栏（M9.6，全端同一个）：线程 / 助手 / 项目 / 更多。点一项 = 切分区（侧栏内容与主区路由一起换，导航到该分区记住的路径）；
 * 选中项是强调色文字 + 一块滑动底板（四等分，按序号定位，
 * 200ms `--ease`，与分区轨道同步；减少动效时由全局规则压掉过渡）。
 * 助手项是 Bots 分区：固定「Bots」+ sparkle，不再取主 Bot（全局助手）的名字与头像（分区里有多个 Bot，各自的身份在侧栏的 Bot 选择条上）；
 * 任一助手对话未读时带未读点。
 * 「更多」项在连接不是 open 时带状态点。
 * 底栏悬浮在分区内容之上（绝对定位贴侧栏底边）：列表照常滚到它下面、从玻璃胶囊后面透出来，不再被一条实底截断；
 * 各分区滚动区底部按 `--tabbar-h`（`tabBarHeight`，由侧栏外壳设置）留白，最后一行能滚到胶囊上方。
 * 胶囊是玻璃（`.glass`，自带模糊）：`inset` 是列侧栏 / 双段抽屉，`safeBottom` 时让出底部安全区。外层不接收指针（胶囊两侧露出的
 * 列表仍可点）。底栏不带 `data-window-drag`（不能拖动窗口）。手机整页侧栏的底栏另画（`phone/PhoneSidebar`）。
 * `tone="rail"`：iPhone Duo 竖栏（`Rail.tsx`）里的网页版本（壳没有原生竖栏时）：同样四项竖着排成一根玻璃胶囊，跟在竖栏的
 * 页头按钮下面；此时侧栏里不再放底栏。四项的数据（`useSectionTabs`）与点按（`useSectionTap`）也给原生竖栏用。
 */
import { type ReactNode, useCallback, useContext, useMemo } from "react";
import { useTranslation } from "react-i18next";
import { useLocation } from "react-router";
import {
	actionById,
	effectiveCombos,
	SECTION_ACTIONS,
	useKeymap,
} from "../../lib/actions";
import {
	SECTION_LABEL_KEYS,
	SECTION_ORDER,
	type SectionId,
	sectionOf,
} from "../../lib/sections";
import { formatCombo } from "../../lib/shortcuts";
import { useConnection, useIndex } from "../../state/stores";
import { uiStore, useUi } from "../../state/ui";
import { useWaitingQueue } from "../attention/waiting-queue";
import { StatusDot } from "../ui/data";
import { Icon, type IconName } from "../ui/icons";
import {
	isSinkLayout,
	preloadSection,
	SectionPreview,
	useSection,
	useSwitchSection,
} from "./useSection";

export const ICONS = {
	threads: "chats",
	assistant: "sparkle",
	projects: "folder",
	more: "more",
} as const satisfies Record<SectionId, IconName>;

/** 胶囊高度与上下外边距：与下面 `outer` 的类名一致，供侧栏外壳设 `--tabbar-h`。 */
const PILL = "52px";
export function tabBarHeight(safeBottom: boolean): string {
	const bottom = safeBottom ? "calc(0.5rem + var(--safe-bottom))" : "0.5rem";
	return `calc(${PILL} + 0.375rem + ${bottom})`;
}

const TAB_DOT =
	"absolute -top-0.5 -right-1 h-[7px] w-[7px] rounded-full bg-accent ring-2 ring-[var(--panel)]";

/** 保留两位小数：亚像素抖动不算矩形变了。 */

/** 底栏四项的数据（网页底栏、原生底栏、原生竖栏共用）。 */
export function useSectionTabs() {
	const { t } = useTranslation();
	const section = useSection();
	const conn = useConnection((s) => s.status);
	const assistantUnread = useIndex((s) => {
		for (const id in s.threads) {
			const th = s.threads[id];
			if (th?.kind === "assistant" && th.unread && !th.archivedAt) return true;
		}
		return false;
	});
	// 收件箱那一行在「线程」「Bot」两个分区里；看不到它的分区才在「线程」上点小点
	const waiting =
		useWaitingQueue().length > 0 &&
		section !== "threads" &&
		section !== "assistant";
	const labels = useMemo<Record<SectionId, string>>(
		() => ({
			threads: t(SECTION_LABEL_KEYS.threads),
			assistant: t(SECTION_LABEL_KEYS.assistant),
			projects: t(SECTION_LABEL_KEYS.projects),
			more: t(SECTION_LABEL_KEYS.more),
		}),
		[t],
	);
	return {
		section,
		labels,
		conn,
		/** 「更多」上状态点的色调（连接不是 open 时显示）。 */
		connTone: conn === "unauthorized" ? ("err" as const) : ("warn" as const),
		assistantUnread,
		waiting,
	};
}

/**
 * 点一项分区。iPhone Duo 竖栏（`rail`）在手机布局里管的是侧栏：收着时展开到这一分区，开着时翻过去，再点当前这项收起；
 * 底下那页不动。其余情况（列侧栏、抽屉）跳到该分区上次停留的页面。
 */
export function useSectionTap(rail: boolean): (key: SectionId) => void {
	const switchSection = useSwitchSection();
	const { pathname } = useLocation();
	return useCallback(
		(key: SectionId) => {
			if (rail && isSinkLayout()) {
				const ui = uiStore.getState();
				const at = ui.phoneSection ?? sectionOf(pathname);
				if (ui.sidebarOpen && at === key) return ui.setSidebar(false);
				ui.setPhoneSection(key);
				ui.setSidebar(true);
				return;
			}
			switchSection(key);
		},
		[rail, switchSection, pathname],
	);
}

export function SectionTabBar({
	tone,
	safeBottom = false,
}: {
	tone: "inset" | "rail";
	safeBottom?: boolean;
}): ReactNode {
	const { t } = useTranslation();
	const { section, labels, conn, connTone, assistantUnread, waiting } =
		useSectionTabs();
	const rail = tone === "rail";
	const map = useKeymap();
	const tap = useSectionTap(rail);
	const picked = useUi((s) => s.phoneSection);
	const preview = useContext(SectionPreview);
	const selected = picked ?? preview ?? section;
	const index = SECTION_ORDER.indexOf(selected);
	const outer = `px-2 pt-1.5 ${safeBottom ? "pb-[calc(0.5rem+var(--safe-bottom))]" : "pb-2"}`;
	return (
		<nav
			aria-label={t("tabBar.label")}
			data-testid="section-tabbar"
			data-tone={tone}
			className={
				rail
					? "pointer-events-none flex shrink-0 justify-center"
					: `pointer-events-none absolute inset-x-0 bottom-0 z-10 ${outer}`
			}
		>
			<div
				className={`glass pointer-events-auto rounded-full p-1 ${rail ? "h-[232px] w-[52px]" : "h-[52px]"}`}
			>
				<div
					className={`relative grid h-full ${rail ? "grid-rows-4" : "grid-cols-4"}`}
				>
					<span
						aria-hidden
						data-testid="section-tabbar-plate"
						className={`absolute top-0 left-0 rounded-full bg-[var(--sb-sel)] transition-[translate] duration-200 ease-[var(--ease)] ${rail ? "h-1/4 w-full" : "h-full w-1/4"}`}
						style={
							rail
								? { translate: `0 ${index * 100}%` }
								: { translate: `${index * 100}%` }
						}
					/>
					{SECTION_ORDER.map((key) => {
						const on = key === selected;
						const label = labels[key];
						const combo = effectiveCombos(
							actionById(SECTION_ACTIONS[key]),
							map,
						)[0];
						return (
							<button
								key={key}
								type="button"
								data-tab={key}
								aria-current={on ? "true" : undefined}
								title={
									combo
										? t("sections.tabTitle", {
												label,
												keys: formatCombo(combo),
											})
										: label
								}
								onPointerEnter={() => preloadSection(key)}
								onFocus={() => preloadSection(key)}
								onClick={() => tap(key)}
								className={`relative z-10 flex min-h-11 min-w-0 flex-col items-center justify-center gap-0.5 rounded-full text-2xs leading-none transition-colors duration-150 ${on ? "font-semibold text-accent-ink" : "font-medium text-muted hover:text-fg"}`}
							>
								<span className="relative inline-flex">
									<Icon
										name={ICONS[key]}
										size={20}
										weight={on ? "fill" : "regular"}
										aria-hidden
									/>
									{key === "threads" && waiting && (
										<span
											role="img"
											data-testid="tabbar-waiting"
											aria-label={t("attention.tab")}
											className={TAB_DOT}
										/>
									)}
									{key === "assistant" && assistantUnread && (
										<span
											role="img"
											data-testid="tabbar-unread"
											aria-label={t("sidebar.unread")}
											className={TAB_DOT}
										/>
									)}
									{key === "more" && conn !== "open" && (
										<span
											data-testid="tabbar-conn"
											className="absolute -top-0.5 -right-1 inline-flex"
										>
											<StatusDot
												tone={connTone}
												label={t(`connection.${conn}`)}
											/>
										</span>
									)}
								</span>
								<span className="max-w-full truncate px-1">{label}</span>
							</button>
						);
					})}
				</div>
			</div>
		</nav>
	);
}
