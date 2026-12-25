/** 复制到剪贴板按钮。没写进去时弹出原文供手动复制，不让人以为已经复制了。 */
import { type ReactNode, useCallback, useRef, useState } from "react";
import { useTranslation } from "react-i18next";
import { copyToClipboard } from "../../lib/clipboard";
import { Icon } from "./icons";
import { Popover } from "./PickerPopover";
import { TextArea } from "./primitives";

export function CopyButton({
	text,
	label,
	ariaLabel,
	testId,
}: {
	text: string;
	/** 可见文字（同时作读屏名） */
	label?: string;
	/** 只给读屏与悬停提示的名字（无可见文字时用） */
	ariaLabel?: string;
	testId?: string;
}): ReactNode {
	const { t } = useTranslation();
	const [state, setState] = useState<"idle" | "done" | "failed">("idle");
	const ref = useRef<HTMLButtonElement>(null);
	const close = useCallback(() => setState("idle"), []);
	const done = state === "done";
	return (
		<>
			<button
				ref={ref}
				type="button"
				data-testid={testId}
				className={`tap inline-flex h-6 items-center gap-1 rounded-sm px-1.5 text-xs transition-colors duration-150 hover:bg-hover ${done ? "text-ok" : "text-faint hover:text-fg"}`}
				onClick={() => {
					void copyToClipboard(text).then((ok) => {
						setState(ok ? "done" : "failed");
						if (ok)
							setTimeout(
								() => setState((s) => (s === "done" ? "idle" : s)),
								1200,
							);
					});
				}}
				aria-label={ariaLabel ?? label ?? t("common.copy")}
				title={label ? undefined : (ariaLabel ?? t("common.copy"))}
			>
				<Icon
					name={done ? "check" : "copy"}
					size={13}
					weight={done ? "bold" : "regular"}
					aria-hidden
				/>
				{label && <span>{done ? t("common.copied") : label}</span>}
			</button>
			{state === "failed" && (
				<CopyByHand text={text} anchor={ref} onClose={close} />
			)}
		</>
	);
}

/** 剪贴板写不进去时的出口：贴着按钮给出原文，打开就全选好。 */
function CopyByHand({
	text,
	anchor,
	onClose,
}: {
	text: string;
	anchor: React.RefObject<HTMLButtonElement | null>;
	onClose(): void;
}): ReactNode {
	const { t } = useTranslation();
	return (
		<Popover
			side="bottom"
			align="end"
			anchor={anchor}
			onClose={onClose}
			className="w-80"
		>
			<div role="alert" className="flex flex-col gap-2 p-2">
				<p className="text-fg text-xs">{t("common.copyFailedTitle")}</p>
				<TextArea
					autoFocus
					readOnly
					rows={Math.min(6, text.split("\n").length)}
					value={text}
					aria-label={t("common.copyText")}
					className="break-all font-mono text-xs"
					onFocus={(e) => e.currentTarget.select()}
				/>
			</div>
		</Popover>
	);
}
