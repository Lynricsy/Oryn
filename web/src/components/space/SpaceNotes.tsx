/**
 * Space 侧栏的「笔记」：主人的笔记（就地编辑，与目标同级）与协调者自己的笔记（只读，可清空）分开显示，都是全文。
 *
 * 两份都带修订号。编辑期间主人的笔记在别处变了，或保存时服务端回 409，保留草稿并让主人选择载入最新还是覆盖；清空协调者的笔记
 * 只对正在显示的那一版生效，它刚改写过就拒绝，看过新内容再清。协调者的笔记可能抄录了不可信内容，按 Markdown 排，其中的 HTML 只当
 * 文字，网页图片不加载、只留链接（同协调者的提问）。没保存的草稿留着：换页签、换页再回来还在编辑。
 */

import { type ReactNode, useRef, useState } from "react";
import { useTranslation } from "react-i18next";
import {
	isNotesConflict,
	SPACE_NOTES_LIMIT,
	type Space,
	type SpaceNotes as SpaceNotesData,
	useClearSpaceAgentNotes,
	usePutSpaceOwnerNotes,
	useSpaceNotes,
} from "../../api/space-queries";
import { confirmAction } from "../../lib/confirm";
import { confirmDiscard, useMounted } from "../../lib/dialog-draft";
import { formatRelative } from "../../lib/format";
import { useKeptDraft } from "../../state/kept-drafts";
import { RAIL_LINK, RailLoadError, RailSection } from "../rail/parts";
import { AskProse, AskScope } from "../thread/AskRich";
import { Callout } from "../ui/data";
import { Button, ErrorText, TextArea } from "../ui/primitives";
import { Skeleton } from "../ui/QueryState";

/** 没保存的草稿与它依据的修订号。 */
interface Draft {
	text: string;
	base: number;
}

type SpaceRef = Pick<Space, "id" | "threadId">;

const NOTE =
	"m-0 mx-2 rounded-lg bg-raised px-3 py-2.5 text-sm leading-[1.65] [overflow-wrap:anywhere]";

function HeadAction({
	label,
	danger = false,
	busy,
	onClick,
	children,
}: {
	/** 读屏用：两份笔记都有自己的按钮 */
	label: string;
	/** 做了找不回来：红字 */
	danger?: boolean;
	busy?: boolean;
	onClick: () => void;
	children: ReactNode;
}): ReactNode {
	return (
		<button
			type="button"
			aria-label={label}
			disabled={busy}
			className={`${RAIL_LINK} h-7 text-xs ${danger ? "text-err!" : ""}`}
			onClick={onClick}
		>
			{children}
		</button>
	);
}

function OwnerEditor({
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
				// 换走后又回来改过的，同样留着
				onDraft((now) => (now && now.text !== text ? { ...now, base } : null));
				if (mounted.current) onClose();
			},
			() => undefined, // 错误显示在下方，草稿留着
		);
	const cancel = async () => {
		if (draft && !(await confirmDiscard(t))) return;
		onDraft(null);
		onClose();
	};
	return (
		<div data-testid="space-owner-editor" className="flex flex-col gap-2 px-2">
			{stale && (
				<Callout tone="warn" role="alert" title={t("space.notes.ownerChanged")}>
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
				autoFocus
				mono={false}
				rows={8}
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
			<p className="m-0 text-faint text-xs">{t("space.notes.noSecrets")}</p>
			{!isNotesConflict(put.error) && <ErrorText error={put.error} />}
			<div className="flex items-center gap-2">
				<span
					role={over ? "alert" : undefined}
					className={`min-w-0 flex-1 text-xs tabular-nums ${over ? "text-err" : "text-faint"}`}
				>
					{over
						? t("space.notes.tooLong", { limit: SPACE_NOTES_LIMIT })
						: `${count} / ${SPACE_NOTES_LIMIT}`}
				</span>
				<Button size="sm" onClick={() => void cancel()}>
					{t("common.cancel")}
				</Button>
				<Button
					size="sm"
					variant="primary"
					busy={put.isPending}
					disabled={draft === null || over || stale}
					onClick={() => draft && void save(draft.base)}
				>
					{t("common.save")}
				</Button>
			</div>
		</div>
	);
}

function AgentNotes({
	space,
	notes,
}: {
	space: SpaceRef;
	notes: SpaceNotesData;
}): ReactNode {
	const { t } = useTranslation();
	const clear = useClearSpaceAgentNotes(space.id);
	const title = t("space.notes.coordinator");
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
		<RailSection
			testId="space-agent-notes"
			title={<span title={t("space.notes.coordinatorHint")}>{title}</span>}
			right={
				notes.notes && (
					<span className="flex items-center gap-1">
						{notes.notesUpdatedAt !== undefined && (
							<span className="font-normal text-2xs text-faint">
								{formatRelative(notes.notesUpdatedAt)}
							</span>
						)}
						<HeadAction
							label={t("space.notes.openLabel", {
								action: t("space.notes.clear"),
								title,
							})}
							danger
							busy={clear.isPending}
							onClick={() => void onClear()}
						>
							{t("space.notes.clear")}
						</HeadAction>
					</span>
				)
			}
		>
			{clear.error && (
				<div className="px-2 pb-2">
					{isNotesConflict(clear.error) ? (
						<Callout tone="warn" role="alert">
							{t("space.notes.coordinatorChanged")}
						</Callout>
					) : (
						<ErrorText error={clear.error} />
					)}
				</div>
			)}
			{notes.notes ? (
				<div
					data-testid="space-agent-notes-text"
					className={`${NOTE} [&_.md]:text-sm! [&_.md]:leading-[1.65]!`}
				>
					<AskScope threadId={space.threadId} text={notes.notes} libraryOnly>
						<AskProse text={notes.notes} />
					</AskScope>
				</div>
			) : (
				<p
					data-testid="space-agent-notes-text"
					className="m-0 px-2 text-faint text-sm"
				>
					{t("space.notes.coordinatorEmpty")}
				</p>
			)}
		</RailSection>
	);
}

export function SpaceNotes({ space }: { space: SpaceRef }): ReactNode {
	const { t } = useTranslation();
	const spaceId = space.id;
	const query = useSpaceNotes(spaceId);
	const [draft, setDraft] = useKeptDraft<Draft | null>(
		`space-notes:${spaceId}`,
		null,
	);
	const [opened, setOpened] = useState(draft !== null);
	const editing = opened || draft !== null;
	const notes = query.data;
	const owner = t("space.notes.owner");
	const action = notes?.ownerNotes
		? t("common.edit")
		: t("space.notes.writeOne");
	return (
		<div data-testid="space-notes">
			<RailLoadError queries={[query]} />
			{!notes ? (
				!query.error && (
					<div className="px-4 pt-2">
						<Skeleton variant="rows" count={3} />
					</div>
				)
			) : (
				<>
					<RailSection
						testId="space-owner-notes"
						title={owner}
						right={
							!editing && (
								<span className="flex items-center gap-1">
									{notes.ownerNotes && notes.ownerUpdatedAt !== undefined && (
										<span className="font-normal text-2xs text-faint">
											{formatRelative(notes.ownerUpdatedAt)}
										</span>
									)}
									<HeadAction
										label={t("space.notes.openLabel", {
											action,
											title: owner,
										})}
										onClick={() => setOpened(true)}
									>
										{action}
									</HeadAction>
								</span>
							)
						}
					>
						{editing ? (
							<OwnerEditor
								spaceId={spaceId}
								notes={notes}
								draft={draft}
								onDraft={setDraft}
								onClose={() => setOpened(false)}
							/>
						) : notes.ownerNotes ? (
							<p className={`${NOTE} whitespace-pre-wrap`}>
								{notes.ownerNotes}
							</p>
						) : (
							<p className="m-0 px-2 text-faint text-sm">
								{t("space.notes.ownerEmpty")}
							</p>
						)}
					</RailSection>
					<AgentNotes space={space} notes={notes} />
				</>
			)}
		</div>
	);
}
