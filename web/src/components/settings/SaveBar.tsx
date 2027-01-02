/**
 * 保存条：表单改过才从卡底浮出来，写明改了哪几项；卡比窗口长时贴着窗口底边（手机弹出键盘时贴着键盘）。
 * 放在 `<form>` 里、作为卡内最后一块；「保存」是提交按钮。没存成时不收，原因写在条里。
 */
import { type ReactNode, useEffect, useRef } from "react";
import { useTranslation } from "react-i18next";
import { usePresence } from "../../lib/presence";
import { Button, ErrorText } from "../ui/primitives";

const LEAVE_MS = 180;

/** 加在有保存条的 `<form>` 上：里面的控件滚进视野时，底下给保存条（和手机键盘）留出位置。 */
export const SAVE_BAR_ROOM =
	"[&_:is(input,textarea,button)]:scroll-mb-[calc(5.5rem+var(--kb-inset))]";

export function SaveBar({
	open,
	changes,
	blocked,
	disabled = false,
	busy,
	error,
	onReset,
}: {
	open: boolean;
	/** 改了哪几项（名字） */
	changes: readonly string[];
	/** 现在不能保存的原因：给了就写在条里 */
	blocked?: string | undefined;
	/** 不能保存，原因已经写在别处（两边都改了要先选） */
	disabled?: boolean;
	busy: boolean;
	error: unknown;
	onReset: () => void;
}): ReactNode {
	const { t } = useTranslation();
	const { mounted, shown } = usePresence(open, LEAVE_MS);
	// 收起的那一下仍写着刚才的几项，不先变空
	const last = useRef(changes);
	if (open) last.current = changes;
	const bar = useRef<HTMLDivElement>(null);
	// 浮出来时可能盖住正在写的那个框：让到条的上面（让多少见 `SAVE_BAR_ROOM`）
	useEffect(() => {
		if (!open) return;
		const timer = setTimeout(() => {
			const at = document.activeElement;
			if (
				at &&
				at !== document.body &&
				bar.current?.closest("form")?.contains(at)
			)
				at.scrollIntoView?.({ block: "nearest", behavior: "smooth" });
		}, LEAVE_MS);
		return () => clearTimeout(timer);
	}, [open]);
	if (!mounted) return null;
	return (
		<div
			ref={bar}
			data-testid="save-bar"
			inert={!open}
			className={`sticky bottom-[var(--kb-inset)] z-10 -mx-3 -mb-3 grid transition-[grid-template-rows,opacity,translate] duration-180 ease-out motion-reduce:transition-none ${shown ? "grid-rows-[1fr]" : "translate-y-2 grid-rows-[0fr] opacity-0"}`}
		>
			{/* 收放时要裁；铺到卡边，阴影不会在卡里面被切出一道线 */}
			<div className="min-h-0 overflow-hidden px-3 pt-3 pb-3">
				<div className="flex flex-col gap-2 rounded-lg border border-border bg-raised py-2 pr-2 pl-3.5 shadow-md">
					<div className="flex items-center gap-2.5">
						<span
							aria-hidden
							className="size-2 shrink-0 rounded-full bg-warn"
						/>
						<div
							role="status"
							className="flex min-w-0 flex-1 flex-col sm:flex-row sm:items-baseline sm:gap-2"
						>
							<span className="shrink-0 font-medium text-sm">
								{t("saveBar.unsaved")}
							</span>
							<span
								className={`min-w-0 text-xs ${blocked ? "text-err" : "text-muted"}`}
							>
								{blocked ?? last.current.join(t("saveBar.separator"))}
							</span>
						</div>
						<Button variant="ghost" disabled={busy} onClick={onReset}>
							{t("saveBar.reset")}
						</Button>
						<Button
							type="submit"
							variant="primary"
							busy={busy}
							disabled={disabled || !!blocked}
						>
							{t("common.save")}
						</Button>
					</div>
					<ErrorText error={error} />
				</div>
			</div>
		</div>
	);
}
