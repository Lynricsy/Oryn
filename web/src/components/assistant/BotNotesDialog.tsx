/**
 * Bot 的备忘（右栏页头「…」菜单里打开）：就地编辑 `main_notes`（上限同服务端，超长不能保存），标题旁「历史」打开
 * `NotesHistory`（被覆盖前的旧版，可恢复）。没保存的草稿由调用方持有：关掉对话框再打开、右栏收起再展开都还在，
 * 保存途中又改的也留着。
 */
import { type ReactNode, useRef } from "react";
import { useTranslation } from "react-i18next";
import {
	NOTES_LIMIT,
	useBotNotes,
	usePutBotNotes,
} from "../../api/bot-queries";
import { Button, Dialog, ErrorText, Spinner, TextArea } from "../ui/primitives";
import { NotesHistory } from "./NotesHistory";

export function BotNotesDialog({
	botId,
	draft,
	onDraft,
	onClose,
}: {
	botId: string;
	/** 没保存的草稿；null = 还没改动，显示服务端的版本 */
	draft: string | null;
	onDraft: (draft: string | null) => void;
	onClose: () => void;
}): ReactNode {
	const { t } = useTranslation();
	const notes = useBotNotes(botId);
	const put = usePutBotNotes(botId);
	const latest = useRef(draft);
	latest.current = draft;
	const saved = notes.data?.text ?? "";
	const text = draft ?? saved;
	const count = [...text].length;
	const over = count > NOTES_LIMIT;
	const dirty = draft !== null && draft !== saved;
	return (
		<Dialog
			open
			onClose={onClose}
			title={t("mainline.notes.title")}
			header={
				<div className="flex min-w-0 items-center gap-2 pt-0.5">
					<h2 className="m-0 min-w-0 truncate font-semibold text-base text-fg tracking-tight">
						{t("mainline.notes.title")}
					</h2>
					{(notes.isFetching || put.isPending) && <Spinner size={12} />}
					<NotesHistory botId={botId} onRestored={() => onDraft(null)} />
				</div>
			}
			footer={
				<>
					<span
						role={over ? "alert" : undefined}
						className="min-w-0 flex-1 self-center text-err text-xs"
					>
						{over ? t("mainline.notes.tooLong", { limit: NOTES_LIMIT }) : ""}
					</span>
					<span
						data-testid="notes-count"
						className={`shrink-0 self-center text-xs tabular-nums ${over ? "text-err" : "text-faint"}`}
					>
						{count} / {NOTES_LIMIT}
					</span>
					<Button
						variant="primary"
						disabled={!dirty || over || put.isPending}
						onClick={() =>
							put.mutate(text, {
								onSuccess: () => {
									if (latest.current === text) onDraft(null);
								},
							})
						}
					>
						{t("common.save")}
					</Button>
				</>
			}
		>
			<div data-testid="bot-side-notes" className="flex flex-col gap-2">
				<p className="m-0 text-muted text-xs">{t("mainline.notes.hint")}</p>
				{notes.isPending ? (
					<div className="flex justify-center py-3 text-muted">
						<Spinner size={14} />
					</div>
				) : notes.isError ? null : (
					<TextArea
						mono={false}
						rows={12}
						className="text-sm"
						aria-label={t("mainline.notes.title")}
						aria-invalid={over || undefined}
						value={text}
						data-draft-kept=""
						onChange={(e) =>
							// 改回原样 = 没写过
							onDraft(e.target.value === saved ? null : e.target.value)
						}
					/>
				)}
				<ErrorText error={notes.error ?? put.error} />
			</div>
		</Dialog>
	);
}
