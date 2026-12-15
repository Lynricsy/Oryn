/**
 * 确认卡结果（`[Oryn confirmation · automatic] …`，见 `lib/oryn-message.ts`）在转录里的紧凑系统行：一个上色的图标 +
 * 「你批准了：设置定时「x」· 已完成」这样的一句话；带详情（执行结果、失败原因、房间上下文）时可展开。
 * 不论原消息以普通消息还是 steer 送达，都不显示成用户气泡或自动消息卡：Bot 读到的原文不变，这里只改呈现。
 */
import { type ReactNode, useState } from "react";
import { useTranslation } from "react-i18next";
import {
	describeOrynHeader,
	type OrynMessage,
	type OrynTone,
	orynTone,
} from "../../lib/oryn-message";
import { Markdown } from "../markdown/Markdown";
import { Icon, type IconName } from "../ui/icons";
import { escapeAngles } from "./NoticeLine";

const TONE: Record<OrynTone, { icon: IconName; className: string }> = {
	ok: { icon: "checkCircle", className: "text-ok" },
	err: { icon: "xCircle", className: "text-err" },
	warn: { icon: "timer", className: "text-warn-ink" },
	neutral: { icon: "xCircle", className: "text-faint" },
};

export function ConfirmationLine({ msg }: { msg: OrynMessage }): ReactNode {
	const { t, i18n } = useTranslation();
	const [open, setOpen] = useState(false);
	const tone = TONE[orynTone(msg)];
	const text = describeOrynHeader(msg, t, i18n.language);
	const body = msg.body.trim();
	return (
		<div
			data-testid="confirmation-line"
			className="flex min-w-0 flex-col gap-1 self-stretch py-0.5 text-muted text-xs"
		>
			<div className="flex min-w-0 items-center gap-1.5">
				<Icon
					name={tone.icon}
					size={13}
					weight="fill"
					aria-hidden
					className={`shrink-0 ${tone.className}`}
				/>
				<span className="min-w-0 break-words">{text}</span>
				{body && (
					<button
						type="button"
						aria-expanded={open}
						aria-label={t(
							open
								? "oryn.confirmation.hideDetail"
								: "oryn.confirmation.showDetail",
						)}
						onClick={() => setOpen((v) => !v)}
						className="inline-grid h-5 w-5 shrink-0 place-items-center rounded text-faint transition-colors duration-150 hover:bg-hover hover:text-fg"
					>
						<Icon
							name="chevronRight"
							size={12}
							className={`transition-transform duration-150 ${open ? "rotate-90" : ""}`}
						/>
					</button>
				)}
			</div>
			{open && body && (
				<div
					data-testid="confirmation-detail"
					className="ml-5 min-w-0 border-border border-l-2 pl-2.5 text-fg [&_.md]:text-xs!"
				>
					{/* 详情可能含执行结果原文：不加载图片 */}
					<Markdown text={escapeAngles(body)} images={false} />
				</div>
			)}
		</div>
	);
}
