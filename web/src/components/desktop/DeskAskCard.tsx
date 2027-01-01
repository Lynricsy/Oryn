/**
 * agent 要你在桌面上做一件事（登录、输验证码……）：谁在等、为了什么，加现在该按的按钮。
 * 右侧栏画面上面和手机「更多」面板里是同一张；宽的地方按钮排到右边。
 */
import type { ReactNode } from "react";
import { useTranslation } from "react-i18next";
import type { Schemas } from "../../api/client";
import { useAsker } from "../thread/asker";
import { IdentityAvatar } from "../ui/IdentityAvatar";

/** 提出请求的是谁：Bot 自己设的头像、role 的头像，都没有才是默认 Agent。 */
export function AskFace({
	threadId,
	size,
}: {
	threadId: string;
	size: number;
}): ReactNode {
	const asker = useAsker(threadId);
	return (
		<IdentityAvatar
			identity={asker?.identity}
			of={asker?.of ?? "agent"}
			size={size}
			{...(asker?.glyph ? { glyph: asker.glyph } : {})}
		/>
	);
}

export function DeskAskCard({
	ask,
	mine,
	className = "",
	children,
	...rest
}: {
	ask: Schemas["OrbDesktopAsk"];
	/** 已经是你在操作 */
	mine: boolean;
	className?: string;
	/** 按钮 */
	children: ReactNode;
	"data-testid": string;
	"data-desk-ask"?: string;
}): ReactNode {
	const { t } = useTranslation();
	const name = useAsker(ask.threadId)?.name;
	return (
		<div {...rest} className={`@container shrink-0 ${className}`}>
			<div className="flex flex-col gap-3 rounded-[20px] bg-[var(--act-base,var(--panel))] p-[13px] shadow-[inset_0_0_0_1px_color-mix(in_oklab,var(--accent)_38%,transparent)] @lg:flex-row @lg:items-center">
				<div className="flex min-w-0 flex-1 items-center gap-[13px]">
					<AskFace threadId={ask.threadId} size={40} />
					<div className="min-w-0 flex-1">
						<div
							className="line-clamp-3 font-semibold text-fg text-sm [overflow-wrap:anywhere]"
							title={ask.reason}
						>
							{ask.reason}
						</div>
						<div className="truncate text-muted text-xs">
							{mine
								? t("deskPanel.control.userShort")
								: name
									? t(`deskPanel.control.waitingBy.${ask.kind}`, { name })
									: t(`deskPanel.control.waiting.${ask.kind}`)}
						</div>
					</div>
				</div>
				<div className="flex shrink-0 gap-2">{children}</div>
			</div>
		</div>
	);
}
