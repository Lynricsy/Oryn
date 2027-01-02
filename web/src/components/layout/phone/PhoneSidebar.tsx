/**
 * 手机的整页侧栏：顶上一行（搜索、通知、新建、回到刚才那段对话）、四个分区、浮着的底栏。
 * - 翻分区只换这一页，底下那段对话不动：从这里回去还是原来的位置，没发的字也在。
 * - 底栏是实的，四周都是列表，不垫渐隐也不垫底色；滚到头时最后一块停在它上面（`--ps-nav`）。
 * - 横屏（`land`）时是左边一列，底栏竖在最左，右边就是对话，所以没有「对话」钮，换成收起。
 */
import "./phone-sidebar.css";
import {
	type CSSProperties,
	memo,
	type ReactNode,
	useContext,
	useRef,
} from "react";
import { useTranslation } from "react-i18next";
import { useLocation, useNavigate } from "react-router";
import { useProjects } from "../../../api/queries";
import { useRoom } from "../../../api/room-queries";
import { useSpaces } from "../../../api/space-queries";
import { useCurrentBotId } from "../../../lib/bots";
import { motionAllowed } from "../../../lib/motion";
import { useRail } from "../../../lib/rail";
import { SECTION_ORDER, type SectionId } from "../../../lib/sections";
import { parseTitleCard } from "../../../lib/title";
import { useIndex } from "../../../state/stores";
import { uiStore, useUi } from "../../../state/ui";
import { useBotName } from "../../assistant/bot-name";
import { NotificationBell } from "../../notify/NotificationBell";
import { openPalette } from "../../palette/palette-state";
import { MemberStack } from "../../room/members";
import { BrandMark, ProjectBadge, StatusDot } from "../../ui/data";
import { Icon } from "../../ui/icons";
import { SectionPanes } from "../SectionPanes";
import { ICONS, useSectionTabs } from "../SectionTabBar";
import { SectionPreview, useSwitchSection } from "../useSection";
import { ThreadPic } from "./PhoneLine";
import { BotFace } from "./PhonePanes";
import { useNativeTabBar } from "./use-native-tab-bar";

const close = () => uiStore.getState().setSidebar(false);

/** 回到刚才那段对话：它的图加「对话」两个字；停在别的页面时写「返回」。 */
function BackTo(): ReactNode {
	const { t } = useTranslation();
	const { pathname } = useLocation();
	const thread = /^\/t\/([^/]+)/.exec(pathname)?.[1];
	const space = /^\/space\/([^/]+)/.exec(pathname)?.[1];
	const room = /^\/assistant\/rooms\/([^/]+)/.exec(pathname)?.[1];
	const project = /^\/projects\/(prj_[^/]+)/.exec(pathname)?.[1];
	const bot = !room && /^\/assistant(\/|$)/.test(pathname);
	let chip: ReactNode = (
		<Icon name={pathname === "/" ? "edit" : "back"} size={16} aria-hidden />
	);
	if (thread) chip = <ThreadChip id={thread} />;
	else if (space) chip = <SpaceChip id={space} />;
	else if (room) chip = <RoomChip id={room} />;
	else if (bot) chip = <BotChip />;
	else if (project) chip = <ProjectChip id={project} />;
	const talk = Boolean(thread || space || room || bot);
	return (
		<button
			type="button"
			className="ps-ret"
			data-testid="sidebar-back"
			data-sidebar-toggle=""
			onClick={close}
		>
			<span className="ps-chip">{chip}</span>
			{t(
				talk
					? "sidebar.chat"
					: pathname === "/"
						? "sidebar.newThreadShort"
						: "sidebar.back",
			)}
			<Icon name="chevronRight" size={14} aria-hidden />
		</button>
	);
}

/** 读屏听得到是哪一条；看得见的只有图。 */
function Which({ name }: { name: string }): ReactNode {
	const { t } = useTranslation();
	return <span className="sr-only">{t("sidebar.backTo", { name })}</span>;
}

function ThreadChip({ id }: { id: string }): ReactNode {
	const { t } = useTranslation();
	const thread = useIndex((s) => s.threads[id]);
	if (!thread) return <Icon name="chats" size={16} aria-hidden />;
	const { icon, text } = parseTitleCard(thread.title);
	return (
		<>
			<Which name={text || t("oryn.untitled")} />
			<ThreadPic thread={thread} size={26} {...(icon ? { icon } : {})} />
		</>
	);
}

function SpaceChip({ id }: { id: string }): ReactNode {
	const space = useSpaces().data?.spaces.find((s) => s.id === id);
	if (!space) return <Icon name="chats" size={16} aria-hidden />;
	return (
		<>
			<Which name={space.name} />
			<ProjectBadge name={space.name} icon={space.icon} size={26} />
		</>
	);
}

function ProjectChip({ id }: { id: string }): ReactNode {
	const project = useProjects().data?.projects.find((p) => p.id === id);
	if (!project) return <Icon name="back" size={16} aria-hidden />;
	return (
		<>
			<Which name={project.name} />
			<ProjectBadge name={project.name} icon={project.icon} size={26} />
		</>
	);
}

function RoomChip({ id }: { id: string }): ReactNode {
	const room = useRoom(id).data;
	if (!room) return <Icon name="room" size={16} aria-hidden />;
	return (
		<>
			<Which name={room.name} />
			<MemberStack members={room.members.slice(0, 2)} size={18} />
		</>
	);
}

function BotChip(): ReactNode {
	const id = useCurrentBotId();
	return (
		<>
			<Which name={useBotName(id)} />
			<BotFace botId={id} size={26} />
		</>
	);
}

/** 浮着的底栏。再点一次当前这项，回到最上面。 */
export function PhoneNav({ land }: { land: boolean }): ReactNode {
	const { t } = useTranslation();
	const tabs = useSectionTabs();
	const { section, labels, conn, connTone, assistantUnread, waiting } = tabs;
	const picked = useUi((s) => s.phoneSection);
	const preview = useContext(SectionPreview);
	const selected = picked ?? preview ?? section;
	const go = useSwitchSection();
	const bar = useRef<HTMLDivElement>(null);
	const ink = useRef<HTMLSpanElement>(null);
	const tap = (key: SectionId) => {
		if (key === selected) {
			bar.current
				?.closest(".ps")
				?.querySelector("[data-active] [data-ps-scroll]")
				?.scrollTo?.({
					top: 0,
					behavior: motionAllowed() ? "smooth" : "instant",
				});
			return;
		}
		// 横屏时右边的页面看得见，和宽屏一样跟着换
		if (land) go(key);
		else uiStore.getState().setPhoneSection(key);
	};
	const covered = useNativeTabBar(bar, ink, {
		enabled: !land,
		selected,
		onTap: tap,
		tabs,
	});
	return (
		<nav
			aria-label={t("tabBar.label")}
			data-testid="section-tabbar"
			className="ps-nav"
		>
			<span ref={ink} hidden className="text-accent-ink" />
			<div
				ref={bar}
				data-tabbar-slot=""
				data-native={covered ? "" : undefined}
				aria-hidden={covered || undefined}
				className="ps-bar"
				style={{ "--i": SECTION_ORDER.indexOf(selected) } as CSSProperties}
			>
				<span aria-hidden className="ps-ink" />
				{SECTION_ORDER.map((key) => (
					<button
						key={key}
						type="button"
						data-tab={key}
						tabIndex={covered ? -1 : undefined}
						aria-current={key === selected ? "true" : undefined}
						onClick={() => tap(key)}
					>
						<span>
							<Icon
								name={ICONS[key]}
								size={22}
								weight={key === selected ? "fill" : "regular"}
								aria-hidden
							/>
							{key === "threads" && waiting && (
								<i role="img" aria-label={t("attention.tab")} />
							)}
							{key === "assistant" && assistantUnread && (
								<i role="img" aria-label={t("sidebar.unread")} />
							)}
							{key === "more" && conn !== "open" && (
								<span className="absolute -top-0.5 -right-1">
									<StatusDot tone={connTone} label={t(`connection.${conn}`)} />
								</span>
							)}
						</span>
						<b>{labels[key]}</b>
					</button>
				))}
			</div>
		</nav>
	);
}

export const PhoneSidebar = memo(function PhoneSidebar({
	land = false,
}: {
	land?: boolean;
}): ReactNode {
	const { t } = useTranslation();
	const navigate = useNavigate();
	// 正停在新建页：右边那颗「新线程」去的就是这里，不再放「＋」
	const fresh = useLocation().pathname === "/" && !land;
	// iPhone Duo 的竖栏里已经有这四项
	const rail = useRail() !== null;
	return (
		<nav
			className="ps"
			data-rail={rail ? "" : undefined}
			data-land={land ? "" : undefined}
			aria-label={t("nav.sidebar")}
		>
			<div className="ps-main">
				<header className="ps-top">
					<span className="ps-logo">
						<BrandMark size={22} />
						<b className="wordmark">Oryn</b>
					</span>
					<button
						type="button"
						className="ps-ib"
						data-testid="sidebar-search"
						aria-label={t("palette.open")}
						onClick={() => openPalette()}
					>
						<Icon name="search" size={21} aria-hidden />
					</button>
					<NotificationBell phone />
					{!fresh && (
						<button
							type="button"
							className="ps-ib ps-new"
							aria-label={t("sidebar.newThread")}
							onClick={() => {
								close();
								navigate("/");
							}}
						>
							<Icon name="plus" size={20} aria-hidden />
						</button>
					)}
					{land ? (
						<button
							type="button"
							className="ps-ib"
							data-sidebar-toggle=""
							aria-label={t("sidebar.collapse")}
							// 横屏这一列停靠着时归 sidebarCollapsed 管，不是抽屉
							onClick={() => uiStore.getState().toggleSidebar()}
						>
							<Icon name="sidebar" size={20} aria-hidden />
						</button>
					) : (
						<BackTo />
					)}
				</header>
				<SectionPanes phone />
			</div>
			{!rail && <PhoneNav land={land} />}
		</nav>
	);
});
