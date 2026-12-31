/**
 * 停靠在输入框上方的询问面板（与输入坞里的 Ask 卡片同一外观：标题栏 + 正文 + 底部按钮），不遮挡页面、不抢键盘：
 * 粘贴的密钥怎么保护、大段粘贴怎么发送都在这里问。面板内按 Esc 等于标题栏右侧的按钮（`onDismiss`）。
 */
import type { ReactNode, Ref } from "react";
import { isImeKeyEvent } from "../../lib/ime";
import { CardScroll } from "../ui/CardScroll";
import { Icon, type IconName } from "../ui/icons";
import { Button } from "../ui/primitives";

/** 选项行：细描边半透明底，选中时强调色描边 + 浅强调底（同 Ask 卡片）。 */
export const PROMPT_OPTION =
	"rounded-lg border px-3 py-2 text-left text-sm transition-colors duration-150";
export const PROMPT_OPTION_IDLE = "border-border bg-panel/60 hover:bg-hover";
export const PROMPT_OPTION_ON = "border-accent bg-accent-soft";

export function ComposerPrompt({
	icon,
	warn = false,
	title,
	dismissLabel,
	onDismiss,
	footer,
	children,
	testId,
	rootRef,
}: {
	icon: IconName;
	/** 警示色徽标（密钥） */
	warn?: boolean;
	title: ReactNode;
	dismissLabel: string;
	/** 标题栏右侧按钮与面板内的 Esc；不给时没有这个按钮（例如正在保存） */
	onDismiss?: () => void;
	footer?: ReactNode;
	children?: ReactNode;
	testId?: string;
	/** 面板根元素（调用方把焦点交回面板时用） */
	rootRef?: Ref<HTMLElement>;
}): ReactNode {
	return (
		<section
			ref={rootRef}
			aria-label={typeof title === "string" ? title : undefined}
			data-testid={testId}
			data-dock-panel=""
			className="flex max-h-dock-card flex-col overflow-hidden border-[var(--glass-line)] border-b"
			onKeyDown={(e) => {
				if (e.key !== "Escape" || !onDismiss) return;
				if (isImeKeyEvent(e.nativeEvent)) return;
				e.preventDefault();
				e.stopPropagation();
				onDismiss();
			}}
		>
			<div
				data-card-head=""
				className="flex shrink-0 items-center gap-2 border-[var(--glass-line)] border-b px-4 py-2.5"
			>
				<span
					className={`grid h-5 w-5 shrink-0 place-items-center rounded-md ${warn ? "bg-warn/15 text-warn-ink" : "bg-accent-soft text-accent"}`}
				>
					<Icon name={icon} size={12} weight="fill" />
				</span>
				<h3 className="min-w-0 flex-1 truncate font-medium text-fg text-sm">
					{title}
				</h3>
				{onDismiss && (
					<Button size="sm" variant="ghost" onClick={onDismiss}>
						{dismissLabel}
					</Button>
				)}
			</div>
			<CardScroll>{children}</CardScroll>
			{footer && (
				<div className="flex shrink-0 flex-wrap justify-end gap-2 px-4 pb-3">
					{footer}
				</div>
			)}
		</section>
	);
}
