/**
 * 备忘历史（M49）：主线备忘每次被整段覆盖前的文本（最近 10 版，新的在前），右栏备忘区与设置页 `BotNotesCard` 共用。
 * - 每版写明谁覆盖的（你 / Bot（带它当时的对话）/ 导入 / 恢复旧版）与时间，选中看全文，「恢复这一版」整段换回去。
 * - 恢复本身也会把当前文本存成一版，所以恢复可以再撤，不用确认；没保存的草稿不在版本里，手里有草稿时先问，恢复成功才丢掉。
 */
import { type ReactNode, useState } from "react";
import { useTranslation } from "react-i18next";
import { Link } from "react-router";
import {
	type BotNotesVersion,
	useBotNotesVersions,
	useRestoreBotNotes,
} from "../../api/bot-memory-queries";
import { confirmAction } from "../../lib/confirm";
import { clearSent, useMounted } from "../../lib/dialog-draft";
import { formatDateTime, formatRelative } from "../../lib/format";
import { showToast } from "../../state/toasts";
import { Icon } from "../ui/icons";
import { Button, Dialog, ErrorText } from "../ui/primitives";
import { LoadError, Skeleton } from "../ui/QueryState";

interface NotesDraft {
	/** 调用方手里没保存的草稿；null = 没有 */
	draft: string | null;
	onDraft: (next: (now: string | null) => string | null) => void;
}

/** 标题行里的「历史」按钮 + 对话框。 */
export function NotesHistory({
	botId,
	draft,
	onDraft,
}: { botId: string } & NotesDraft): ReactNode {
	const { t } = useTranslation();
	const [open, setOpen] = useState(false);
	return (
		<>
			<button
				type="button"
				data-testid="notes-history"
				className="inline-flex shrink-0 items-center gap-1 rounded-md px-1.5 py-0.5 font-normal text-faint text-xs transition-colors duration-150 hover:bg-hover hover:text-fg"
				onClick={() => setOpen(true)}
			>
				<Icon name="history" size={12} aria-hidden />
				{t("proactive.notesHistory.open")}
			</button>
			{open && (
				<NotesHistoryDialog
					botId={botId}
					onClose={() => setOpen(false)}
					draft={draft}
					onDraft={onDraft}
				/>
			)}
		</>
	);
}

function NotesHistoryDialog({
	botId,
	onClose,
	draft,
	onDraft,
}: { botId: string; onClose: () => void } & NotesDraft): ReactNode {
	const { t } = useTranslation();
	const q = useBotNotesVersions(botId);
	const restore = useRestoreBotNotes(botId);
	const mounted = useMounted();
	const [picked, setPicked] = useState<number | null>(null);
	const items = q.data?.items ?? [];
	const chosen = items.find((v) => v.id === picked) ?? items[0];
	const run = async (versionId: number) => {
		if (
			draft !== null &&
			!(await confirmAction({
				title: t("proactive.notesHistory.discardTitle"),
				body: t("proactive.notesHistory.discardBody"),
				action: t("proactive.notesHistory.discardAction"),
			}))
		)
			return;
		try {
			await restore.mutateAsync(versionId);
		} catch {
			return; // 错误显示在对话框里，草稿留着
		}
		// 等应答时可能已关掉对话框接着写：只丢掉问过的那份
		onDraft(clearSent<string | null>(draft, null));
		showToast({ text: t("proactive.notesHistory.restored") });
		if (mounted.current) onClose();
	};
	return (
		<Dialog
			open
			wide
			onClose={onClose}
			title={t("proactive.notesHistory.title")}
			footer={
				<>
					<Button variant="ghost" onClick={onClose}>
						{t("common.close")}
					</Button>
					<Button
						variant="primary"
						icon="undo"
						busy={restore.isPending}
						disabled={!chosen}
						onClick={() => chosen && void run(chosen.id)}
					>
						{t("proactive.notesHistory.restore")}
					</Button>
				</>
			}
		>
			<div data-testid="notes-history-dialog" className="flex flex-col gap-3">
				<p className="m-0 text-muted text-xs leading-normal">
					{t("proactive.notesHistory.hint")}
				</p>
				<LoadError query={q} />
				{q.isPending ? (
					<Skeleton variant="rows" />
				) : !q.data ? null : items.length === 0 ? (
					<p className="m-0 rounded-md bg-inset px-3 py-2.5 text-faint text-sm">
						{t("proactive.notesHistory.empty")}
					</p>
				) : (
					<>
						<ul className="m-0 flex list-none flex-col gap-0.5 p-0">
							{items.map((v) => (
								<li key={v.id}>
									<VersionRow
										version={v}
										selected={v.id === chosen?.id}
										onPick={() => setPicked(v.id)}
									/>
								</li>
							))}
						</ul>
						{chosen && (
							<div className="flex flex-col gap-1">
								<span className="text-2xs text-faint">
									{t("proactive.notesHistory.textOf", {
										when: formatDateTime(
											chosen.notesUpdatedAt ?? chosen.savedAt,
										),
									})}
								</span>
								<p
									data-testid="notes-history-text"
									className="m-0 max-h-72 overflow-y-auto whitespace-pre-wrap break-words rounded-md bg-inset px-3 py-2 text-sm"
								>
									{chosen.text || t("proactive.notesHistory.blank")}
								</p>
							</div>
						)}
					</>
				)}
				<ErrorText error={restore.error} />
			</div>
		</Dialog>
	);
}

function VersionRow({
	version: v,
	selected,
	onPick,
}: {
	version: BotNotesVersion;
	selected: boolean;
	onPick: () => void;
}): ReactNode {
	const { t } = useTranslation();
	return (
		<div
			data-notes-version={v.id}
			className={`flex min-w-0 items-center gap-2 rounded-md px-2.5 py-1.5 text-sm transition-colors duration-150 ${selected ? "bg-active" : "hover:bg-hover"}`}
		>
			<button
				type="button"
				aria-pressed={selected}
				className="flex min-w-0 flex-1 flex-col items-start gap-0.5 text-left"
				onClick={onPick}
			>
				<span className="flex min-w-0 max-w-full items-baseline gap-2">
					<span className="shrink-0 text-fg">
						{t(`proactive.notesHistory.by.${v.by}`)}
					</span>
					<span className="shrink-0 text-2xs text-muted tabular-nums">
						{formatRelative(v.savedAt)}
					</span>
				</span>
				<span className="w-full truncate text-faint text-xs">
					{v.text.split("\n")[0] || t("proactive.notesHistory.blank")}
				</span>
			</button>
			{v.by === "bot" && v.threadId && (
				<Link
					to={`/t/${encodeURIComponent(v.threadId)}`}
					className="shrink-0 rounded-md px-1.5 py-0.5 text-faint text-xs transition-colors duration-150 hover:bg-hover hover:text-fg"
				>
					{t("proactive.notesHistory.openThread")}
				</Link>
			)}
		</div>
	);
}
