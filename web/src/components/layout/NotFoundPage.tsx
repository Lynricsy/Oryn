/**
 * 地址里的对象不存在（已删除或链接不对）时的整页：带顶栏，一句说明，一个返回按钮。
 * 只在服务端明确答复「不存在」时用；没读到（断网、服务器出错）用 `LoadError`，给重试。
 */
import type { ReactNode } from "react";
import { useTranslation } from "react-i18next";
import { useNavigate } from "react-router";
import { ApiError } from "../../api/client";
import { useBreakpoint } from "../../lib/viewport";
import {
	uiStore,
	usePageChromeLeft,
	useSidebarToggleShown,
} from "../../state/ui";
import { Sheet } from "../ui/data";
import { Icon, type IconName } from "../ui/icons";
import { Button, EmptyState, IconButton } from "../ui/primitives";
import { ChromeLead, WindowControls } from "./WindowControls";

/** 每种对象的图标与返回去处。 */
const KINDS = {
	thread: { icon: "chats", to: "/", back: "home" },
	space: { icon: "target", to: "/", back: "home" },
	item: { icon: "target", to: "/", back: "home" },
	room: { icon: "room", to: "/assistant", back: "bots" },
	box: { icon: "hardDrives", to: "/boxes", back: "boxes" },
} as const satisfies Record<
	string,
	{ icon: IconName; to: string; back: string }
>;

export function isMissing(error: unknown): boolean {
	return error instanceof ApiError && error.status === 404;
}

export function NotFoundPage({
	kind,
}: {
	kind: keyof typeof KINDS;
}): ReactNode {
	const { t } = useTranslation();
	const navigate = useNavigate();
	const expanded = useBreakpoint() === "expanded";
	const sidebarToggle = useSidebarToggleShown();
	const chromeLeft = usePageChromeLeft();
	const { icon, to, back } = KINDS[kind];
	return (
		<Sheet
			inset={expanded}
			className="flex h-full min-h-0 min-w-0 flex-1 flex-col"
		>
			<header
				data-window-drag=""
				className="flex h-12 shrink-0 items-center gap-2 border-border border-b px-3"
			>
				<ChromeLead show={chromeLeft} />
				{sidebarToggle && (
					<IconButton
						icon={expanded ? "sidebar" : "menu"}
						label={t("nav.sidebar")}
						data-sidebar-toggle=""
						onClick={() => uiStore.getState().toggleSidebar()}
					/>
				)}
				<Icon name={icon} size={16} className="shrink-0 text-faint" />
				<h1 className="min-w-0 flex-1 truncate font-semibold text-sm">
					{t(`notFoundPage.kind.${kind}`)}
				</h1>
				<WindowControls side="right" className="-mr-1" />
			</header>
			<div
				data-testid="not-found"
				className="flex min-h-0 flex-1 items-center justify-center pb-safe"
			>
				<EmptyState icon={icon} title={t(`notFoundPage.${kind}`)}>
					<Button className="mt-2" onClick={() => navigate(to)}>
						{t(`notFoundPage.back.${back}`)}
					</Button>
				</EmptyState>
			</div>
		</Sheet>
	);
}
