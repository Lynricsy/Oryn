/**
 * Bot 的备忘（右栏页头「…」菜单里打开）：就地编辑 `main_notes`（上限同服务端，超长不能保存），标题旁「历史」打开
 * `NotesHistory`（被覆盖前的旧版，可恢复）。没保存的草稿由调用方持有：关掉对话框再打开、右栏收起再展开都还在，
 * 保存途中又改的也留着；关掉对话框之后才存成的，草稿照样清掉。
 */
import type { ReactNode } from "react";
import { useTranslation } from "react-i18next";
import {
	NOTES_LIMIT,
	useBotNotes,
	usePutBotNotes,
} from "../../api/bot-queries";
import { clearSent } from "../../lib/dialog-draft";
import { useDropSavedDraft } from "../../state/kept-drafts";
import { InfoTip } from "../ui/InfoTip";
import { Button, Dialog, ErrorText, Spinner, TextArea } from "../ui/primitives";
import { LoadError, Skeleton } from "../ui/QueryState";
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
	onDraft: (next: (now: string | null) => string | null) => void;
	onClose: () => void;
}): ReactNode {
	const { t } = useTranslation();
	const notes = useBotNotes(botId);
	const put = usePutBotNotes(botId);
	useDropSavedDraft(draft, notes.data?.text, onDraft);
	// 用 mutateAsync：关掉对话框后 `mutate` 的回调不再执行，存成的草稿会留下来盖住 Bot 之后写的
	const save = (sent: string) =>
		put.mutateAsync(sent).then(
			() => onDraft(clearSent<string | null>(sent, null)),
			() => undefined, // 错误显示在下方，草稿留着
		);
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
					<InfoTip label={t("ui.tipOf", { name: t("mainline.notes.title") })}>
						{t("mainline.notes.hint")}
					</InfoTip>
					{(notes.isFetching || put.isPending) && <Spinner size={12} />}
					<NotesHistory
						botId={botId}
						draft={dirty ? draft : null}
						onDraft={onDraft}
					/>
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
						{/* 没读到备忘时字数未知，不显示成 0 */}
						{(notes.data || draft !== null) && `${count} / ${NOTES_LIMIT}`}
					</span>
					<Button
						variant="primary"
						busy={put.isPending}
						disabled={!notes.data || !dirty || over}
						onClick={() => void save(text)}
					>
						{t("common.save")}
					</Button>
				</>
			}
		>
			<div data-testid="bot-side-notes" className="flex flex-col gap-2">
				<LoadError query={notes} />
				{notes.isPending ? (
					<Skeleton variant="block" height={260} />
				) : notes.isLoadingError ? null : (
					<TextArea
						mono={false}
						rows={12}
						className="text-sm"
						aria-label={t("mainline.notes.title")}
						aria-invalid={over || undefined}
						value={text}
						data-draft-kept=""
						onChange={(e) => {
							const next = e.target.value;
							onDraft(() => next);
						}}
					/>
				)}
				<ErrorText error={put.error} />
			</div>
		</Dialog>
	);
}
