/**
 * Space 页的「笔记」小节：主人的笔记（可编辑，与目标同级）与协调者自己的笔记（只读，可清空）分开显示，各开一个对话框。
 *
 * 两份都带修订号。编辑期间主人的笔记在别处变了，或保存时服务端回 409，保留草稿并让主人选择载入最新还是覆盖；清空协调者的笔记
 * 只对正在显示的那一版生效，它刚改写过就拒绝，看过新内容再清。协调者的笔记可能抄录了不可信内容，按纯文本显示，不渲染 Markdown
 * （不会加载其中的图片与链接）。
 */

import { type ReactNode, useRef, useState } from "react";
import { useTranslation } from "react-i18next";
import {
	isNotesConflict,
	SPACE_NOTES_LIMIT,
	type SpaceNotes as SpaceNotesData,
	useClearSpaceAgentNotes,
	usePutSpaceOwnerNotes,
	useSpaceNotes,
} from "../../api/space-queries";
import { confirmAction } from "../../lib/confirm";
import { useMounted } from "../../lib/dialog-draft";
import { formatRelative } from "../../lib/format";
import { useKeptDraft } from "../../state/kept-drafts";
import { Callout } from "../ui/data";
import { Button, Dialog, ErrorText, TextArea } from "../ui/primitives";
import { EmptyLine, LoadError, Skeleton } from "../ui/QueryState";

/** 没保存的草稿与它依据的修订号。 */
interface Draft {
	text: string;
	base: number;
}

function NoteCard({
	title,
	text,
	empty,
	updatedAt,
	action,
	testId,
	onOpen,
}: {
	title: string;
	text: string;
	empty: string;
	updatedAt?: number;
	action: string;
	testId: string;
	onOpen: () => void;
}): ReactNode {
	const { t } = useTranslation();
	return (
		<div
			data-testid={testId}
			className="flex flex-col gap-1 rounded-md border border-border px-3 py-2"
		>
			<div className="flex items-center gap-2">
				<h4 className="m-0 min-w-0 flex-1 truncate font-medium text-fg text-xs">
					{title}
				</h4>
				{text && updatedAt !== undefined && (
					<span className="shrink-0 text-faint text-xs">
						{formatRelative(updatedAt)}
					</span>
				)}
				<Button
					size="sm"
					variant="ghost"
					aria-label={t("space.notes.openLabel", { action, title })}
					onClick={onOpen}
				>
					{action}
				</Button>
			</div>
			<p
				className={`m-0 line-clamp-3 whitespace-pre-wrap text-xs leading-relaxed [overflow-wrap:anywhere] ${text ? "text-muted" : "text-faint"}`}
			>
				{text || empty}
			</p>
		</div>
	);
}

function OwnerNotesDialog({
	spaceId,
	notes,
	draft,
	onDraft,
	onClose,
}: {
	spaceId: string;
	notes: SpaceNotesData;
	draft: Draft | null;
	onDraft: (next: Draft | null | ((now: Draft | null) => Draft | null)) => void;
	onClose: () => void;
}): ReactNode {
	const { t } = useTranslation();
	const put = usePutSpaceOwnerNotes(spaceId);
	const text = draft?.text ?? notes.ownerNotes;
	const latest = useRef(text);
	latest.current = text;
	const count = [...text.trim()].length;
	const over = count > SPACE_NOTES_LIMIT;
	const stale =
		draft !== null && draft.base !== notes.ownerRevision && !put.isPending;
	const mounted = useMounted();
	// 用 mutateAsync：换页后 `mutate` 的回调不再执行，存成的草稿会留下来
	const save = (baseRevision: number) =>
		put.mutateAsync({ text, baseRevision }).then(
			(saved) => {
				const base = saved.ownerRevision;
				// 保存途中又改过：留着，从刚存下的这一版接着编辑
				if (mounted.current && latest.current !== text) {
					onDraft({ text: latest.current, base });
					return;
				}
				// 关掉对话框后又打开改过的，同样留着
				onDraft((now) => (now && now.text !== text ? { ...now, base } : null));
				if (mounted.current) onClose();
			},
			() => undefined, // 错误显示在下方，草稿留着
		);
	return (
		<Dialog
			open
			onClose={onClose}
			title={t("space.notes.owner")}
			footer={
				<>
					<span
						role={over ? "alert" : undefined}
						className={`min-w-0 flex-1 self-center text-xs tabular-nums ${over ? "text-err" : "text-faint"}`}
					>
						{over
							? t("space.notes.tooLong", { limit: SPACE_NOTES_LIMIT })
							: `${count} / ${SPACE_NOTES_LIMIT}`}
					</span>
					<Button onClick={onClose}>{t("common.cancel")}</Button>
					<Button
						variant="primary"
						busy={put.isPending}
						disabled={
							draft === null || draft.text === notes.ownerNotes || over || stale
						}
						onClick={() => draft && void save(draft.base)}
					>
						{t("common.save")}
					</Button>
				</>
			}
		>
			<div className="flex flex-col gap-2">
				<p className="m-0 text-muted text-xs">{t("space.notes.ownerHint")}</p>
				{stale && (
					<Callout
						tone="warn"
						role="alert"
						title={t("space.notes.ownerChanged")}
					>
						<p className="m-0 max-h-32 overflow-y-auto whitespace-pre-wrap [overflow-wrap:anywhere]">
							{notes.ownerNotes || t("space.notes.ownerEmpty")}
						</p>
						<div className="mt-2 flex flex-wrap gap-2">
							<Button
								size="sm"
								onClick={() => {
									put.reset();
									onDraft(null);
								}}
							>
								{t("space.notes.useLatest")}
							</Button>
							<Button
								size="sm"
								disabled={over}
								onClick={() => void save(notes.ownerRevision)}
							>
								{t("space.notes.overwrite")}
							</Button>
						</div>
					</Callout>
				)}
				<TextArea
					mono={false}
					rows={12}
					className="text-sm"
					aria-label={t("space.notes.owner")}
					aria-invalid={over || undefined}
					value={text}
					data-draft-kept=""
					onChange={(e) =>
						// 改回原样 = 没写过
						onDraft(
							e.target.value === notes.ownerNotes
								? null
								: {
										text: e.target.value,
										base: draft?.base ?? notes.ownerRevision,
									},
						)
					}
				/>
				{!isNotesConflict(put.error) && <ErrorText error={put.error} />}
			</div>
		</Dialog>
	);
}

function AgentNotesDialog({
	spaceId,
	notes,
	onClose,
}: {
	spaceId: string;
	notes: SpaceNotesData;
	onClose: () => void;
}): ReactNode {
	const { t } = useTranslation();
	const clear = useClearSpaceAgentNotes(spaceId);
	const onClear = async () => {
		// 确认框开着时协调者可能又改写了：清空的始终是点按钮时看到的那一版
		const { notesRevision } = notes;
		const ok = await confirmAction({
			title: t("space.notes.clearConfirm"),
			body: t("space.notes.clearConfirmBody"),
			action: t("space.notes.clear"),
			danger: true,
		});
		if (ok) clear.mutate(notesRevision);
	};
	return (
		<Dialog
			open
			onClose={onClose}
			title={t("space.notes.coordinator")}
			footer={
				<>
					<Button
						variant="danger"
						pending={clear.isPending}
						disabled={!notes.notes}
						onClick={() => void onClear()}
					>
						{t("space.notes.clear")}
					</Button>
					<Button onClick={onClose}>{t("common.close")}</Button>
				</>
			}
		>
			<div className="flex flex-col gap-2">
				<p className="m-0 text-muted text-xs">
					{t("space.notes.coordinatorHint")}
				</p>
				{isNotesConflict(clear.error) ? (
					<Callout tone="warn" role="alert">
						{t("space.notes.coordinatorChanged")}
					</Callout>
				) : (
					<ErrorText error={clear.error} />
				)}
				{notes.notes ? (
					<p
						data-testid="space-agent-notes-text"
						className="m-0 whitespace-pre-wrap text-fg text-sm leading-relaxed [overflow-wrap:anywhere]"
					>
						{notes.notes}
					</p>
				) : (
					<EmptyLine testId="space-agent-notes-text">
						{t("space.notes.coordinatorEmpty")}
					</EmptyLine>
				)}
			</div>
		</Dialog>
	);
}

export function SpaceNotes({ spaceId }: { spaceId: string }): ReactNode {
	const { t } = useTranslation();
	const query = useSpaceNotes(spaceId);
	const [open, setOpen] = useState<"owner" | "coordinator" | null>(null);
	const [draft, setDraft] = useKeptDraft<Draft | null>(
		`space-notes:${spaceId}`,
		null,
	);
	const notes = query.data;
	return (
		<section data-testid="space-notes" className="flex flex-col gap-1.5">
			<h3 className="font-semibold text-muted text-xs">
				{t("space.notes.title")}
			</h3>
			<LoadError query={query} />
			{!notes ? (
				!query.error && <Skeleton variant="rows" count={2} />
			) : (
				<>
					<NoteCard
						testId="space-owner-notes"
						title={t("space.notes.owner")}
						text={notes.ownerNotes}
						empty={t("space.notes.ownerEmpty")}
						updatedAt={notes.ownerUpdatedAt}
						action={t("common.edit")}
						onOpen={() => setOpen("owner")}
					/>
					<NoteCard
						testId="space-agent-notes"
						title={t("space.notes.coordinator")}
						text={notes.notes}
						empty={t("space.notes.coordinatorEmpty")}
						updatedAt={notes.notesUpdatedAt}
						action={t("space.notes.view")}
						onOpen={() => setOpen("coordinator")}
					/>
					{open === "owner" && (
						<OwnerNotesDialog
							spaceId={spaceId}
							notes={notes}
							draft={draft}
							onDraft={setDraft}
							onClose={() => setOpen(null)}
						/>
					)}
					{open === "coordinator" && (
						<AgentNotesDialog
							spaceId={spaceId}
							notes={notes}
							onClose={() => setOpen(null)}
						/>
					)}
				</>
			)}
		</section>
	);
}
