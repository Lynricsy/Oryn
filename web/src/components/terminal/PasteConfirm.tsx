/**
 * 终端粘贴预览（`confirmPaste` 的宿主，挂在终端面板里）：显示目标终端、行数、末尾换行与 bracketed paste 状态，
 * 内容可编辑。默认按钮「插入（不执行）」去掉末尾换行后整块粘贴；终端没开 bracketed paste 时它只接受单行，
 * 多行内容要用户明确点「执行」。
 */
import { type ReactNode, useState } from "react";
import { useTranslation } from "react-i18next";
import { useStore } from "zustand";
import { Callout } from "../ui/data";
import { Button, Dialog } from "../ui/primitives";
import {
	canInsert,
	type PasteTarget,
	pasteStore,
	settlePaste,
	stripControls,
	stripTrailingNewlines,
} from "./paste";

export function PasteConfirmHost(): ReactNode {
	const pending = useStore(pasteStore, (s) => s.pending);
	if (!pending) return null;
	return (
		<PasteConfirm
			key={pending.id}
			text={pending.text}
			target={pending.target}
		/>
	);
}

function PasteConfirm({
	text,
	target,
}: {
	text: string;
	target: PasteTarget;
}): ReactNode {
	const { t } = useTranslation();
	const [value, setValue] = useState(() => stripControls(text));
	const [bracketed, setBracketed] = useState(() => target.bracketed());
	const removed = [...text].length - [...stripControls(text)].length;
	const lines = stripTrailingNewlines(value).split(/\r\n|\r|\n/).length;
	const trailing = /[\r\n]$/.test(value);
	const insertable = canInsert(value, bracketed);
	const insert = () => {
		// 预览期间程序可能切换 bracketed paste：写入前再取一次
		const now = target.bracketed();
		setBracketed(now);
		if (canInsert(value, now)) settlePaste("insert", value);
	};
	return (
		<Dialog
			open
			onClose={() => settlePaste("cancel", "")}
			title={t("terminal.pasteGuard.title", {
				name: target.name || t("terminal.title"),
			})}
			wrapTitle
			wide
			footer={
				<>
					<Button variant="ghost" onClick={() => settlePaste("cancel", "")}>
						{t("common.cancel")}
					</Button>
					<Button
						variant="danger"
						data-testid="paste-execute"
						onClick={() => settlePaste("execute", value)}
					>
						{t("terminal.pasteGuard.execute")}
					</Button>
					<Button
						variant="primary"
						data-testid="paste-insert"
						autoFocus={insertable}
						disabled={!insertable}
						onClick={insert}
					>
						{t("terminal.pasteGuard.insert")}
					</Button>
				</>
			}
		>
			<div className="space-y-2">
				<p
					data-testid="paste-facts"
					className="flex flex-wrap gap-x-3 gap-y-1 text-muted text-xs"
				>
					<span>{t("terminal.pasteGuard.lines", { count: lines })}</span>
					<span>
						{t(
							trailing
								? "terminal.pasteGuard.trailing"
								: "terminal.pasteGuard.noTrailing",
						)}
					</span>
					<span>
						{t(
							bracketed
								? "terminal.pasteGuard.bracketedOn"
								: "terminal.pasteGuard.bracketedOff",
						)}
					</span>
				</p>
				<textarea
					aria-label={t("terminal.pasteGuard.content")}
					autoFocus={!insertable}
					rows={Math.min(Math.max(lines, 3), 10)}
					spellCheck={false}
					value={value}
					onChange={(e) => setValue(e.target.value)}
					className="block w-full resize-y rounded-md border border-border bg-inset px-2.5 py-2 font-mono text-fg text-xs outline-none focus:border-accent/60"
				/>
				{removed > 0 && (
					<p className="text-muted text-xs">
						{t("terminal.pasteGuard.controlsRemoved", { count: removed })}
					</p>
				)}
				<Callout
					tone={insertable ? "neutral" : "warn"}
					icon={insertable ? "info" : "alert"}
				>
					<span data-testid="paste-hint">
						{insertable
							? t("terminal.pasteGuard.insertHint")
							: bracketed
								? t("terminal.pasteGuard.emptyHint")
								: t("terminal.pasteGuard.unsafeHint")}
					</span>
				</Callout>
			</div>
		</Dialog>
	);
}
