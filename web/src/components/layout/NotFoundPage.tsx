/**
 * 地址里的对象不存在（已删除或链接不对）时的整页：带顶栏，一句说明，一个返回按钮。
 * 只在服务端明确答复「不存在」时用；没读到（断网、服务器出错）用 `LoadError`，给重试。
 */
import type { ReactNode } from "react";
import { useTranslation } from "react-i18next";
import { useNavigate } from "react-router";
import { ApiError } from "../../api/client";
import { useBreakpoint } from "../../lib/viewport";
import { Sheet } from "../ui/data";
import type { IconName } from "../ui/icons";
import { Button, EmptyState } from "../ui/primitives";
import { PageHeader } from "./PageHeader";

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
	const { icon, to, back } = KINDS[kind];
	return (
		<Sheet
			inset={expanded}
			className="relative flex h-full min-h-0 min-w-0 flex-1 flex-col"
		>
			<PageHeader
				icon={icon}
				title={t(`notFoundPage.kind.${kind}`)}
				nav={{
					id: `missing:${kind}`,
					back: to,
					menu: [
						[
							{
								key: "back",
								icon,
								label: t(`notFoundPage.back.${back}`),
								onSelect: () => navigate(to),
							},
						],
					],
				}}
			/>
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
