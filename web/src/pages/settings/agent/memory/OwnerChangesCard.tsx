/**
 * 「整理记录」（M49，`GET owner-memory/changes`）：主题卡下面，主人记忆的每一条改动——每日整理新建、归档、保留、刷新主题，
 * 事实失效与恢复，按来源遗忘与排除，以及撤销本身。
 * - 同一次整理（`runId` 相同、相邻）的改动并成一组，组头写是谁做的（每日整理 / 你 / Bot / 撤销）与时间；没有 `runId` 的各自一组。
 * - 往前翻用 `before` 游标，一页页接在下面（「加载更早的」）。
 * - 可撤销的（主题新建 / 归档 / 恢复、事实失效 / 恢复）给「撤销」，撤销前确认（撤销本身也记一条、不能再撤）；
 *   已撤销的标「已撤销」；不可撤的写明原因（保留与刷新没有可撤的内容、删掉的原文回不来、撤销记录不能再撤）。
 * - 刷新记录带刷新前那一版（`before.versionId`）时，给「固定刷新前的版本」：固定只改注入用的文本，不回滚 Hindsight 里的主题。
 */
import type { ReactNode } from "react";
import { useTranslation } from "react-i18next";
import {
	type OwnerMemoryChange,
	useOwnerMemoryChanges,
	usePinOwnerMemoryTopicVersion,
	useUndoOwnerMemoryChange,
} from "../../../../api/owner-memory-queries";
import {
	EmptyPanel,
	GroupNote,
} from "../../../../components/settings/agent-config-ui";
import { Badge } from "../../../../components/ui/data";
import { Icon, type IconName } from "../../../../components/ui/icons";
import { Button, Spinner } from "../../../../components/ui/primitives";
import { Skeleton } from "../../../../components/ui/QueryState";
import { Group, GroupList } from "../../../../components/ui/workbench";
import { confirmAction } from "../../../../lib/confirm";
import { formatDateTime, formatRelative } from "../../../../lib/format";
import { MemoryError } from "./errors";
import { ItemRow } from "./rows";

type ChangeKind = OwnerMemoryChange["kind"];

const KIND_ICON: Record<ChangeKind, IconName> = {
	topic_created: "plus",
	topic_archived: "archive",
	topic_restored: "undo",
	topic_kept: "check",
	topic_refreshed: "refresh",
	fact_invalidated: "xCircle",
	fact_restored: "checkCircle",
	source_forgotten: "trash",
};

/** 相邻、`runId` 相同的改动并成一组；没有 `runId` 的各自一组。 */
export function groupChanges(
	items: readonly OwnerMemoryChange[],
): OwnerMemoryChange[][] {
	const out: OwnerMemoryChange[][] = [];
	for (const c of items) {
		const last = out[out.length - 1];
		if (last && c.runId && last[0]?.runId === c.runId) last.push(c);
		else out.push([c]);
	}
	return out;
}

/** 不可撤的原因键（`memoryPage.owner.changes.why.<key>`）。 */
function notUndoableReason(
	c: OwnerMemoryChange,
): "undo" | "exclusion" | "forgotten" | "refreshed" | "kept" | "other" {
	if (c.by === "undo") return "undo";
	if (c.kind === "source_forgotten")
		return c.after?.exclusion ? "exclusion" : "forgotten";
	if (c.kind === "topic_refreshed") return "refreshed";
	if (c.kind === "topic_kept") return "kept";
	return "other";
}

export function OwnerChangesCard(): ReactNode {
	const { t } = useTranslation();
	const q = useOwnerMemoryChanges();
	const undo = useUndoOwnerMemoryChange();
	const pin = usePinOwnerMemoryTopicVersion();
	const items = q.data?.pages.flatMap((p) => p.items) ?? [];
	const groups = groupChanges(items);
	return (
		<Group
			id="owner-changes"
			title={t("memoryPage.owner.changes.title")}
			tip={t("memoryPage.owner.changes.tip")}
			action={(q.isFetching || undo.isPending || pin.isPending) && <Spinner />}
		>
			<div data-testid="owner-changes" className="contents">
				<MemoryError step="ownerLoadChanges" query={q} />
				{q.isPending ? (
					<Skeleton count={3} />
				) : q.isLoadingError ? null : groups.length === 0 ? (
					<EmptyPanel>{t("memoryPage.owner.changes.empty")}</EmptyPanel>
				) : (
					<GroupList>
						{groups.map((g) => (
							<ChangeGroup
								key={g[0]?.id}
								changes={g}
								busy={undo.isPending || pin.isPending}
								onUndo={(c, label) =>
									void confirmAction({
										title: t("memoryPage.owner.changes.undoConfirm", {
											what: label,
										}),
										body: t("memoryPage.owner.changes.undoConfirmBody"),
										action: t("memoryPage.owner.changes.undo"),
									}).then((ok) => ok && undo.mutate(c.id))
								}
								onPin={(topicId, versionId) =>
									pin.mutate({ topicId, versionId })
								}
							/>
						))}
					</GroupList>
				)}
				{q.hasNextPage && (
					<div className="flex justify-end px-1.5">
						<Button
							size="sm"
							icon="chevronDown"
							busy={q.isFetchingNextPage}
							onClick={() => void q.fetchNextPage()}
						>
							{t("memoryPage.owner.changes.more")}
						</Button>
					</div>
				)}
				<MemoryError step="ownerUndoChange" error={undo.error} />
				<MemoryError step="ownerPinVersion" error={pin.error} />
			</div>
			<GroupNote>{t("memoryPage.owner.changes.hint")}</GroupNote>
		</Group>
	);
}

function ChangeGroup({
	changes,
	busy,
	onUndo,
	onPin,
}: {
	changes: OwnerMemoryChange[];
	busy: boolean;
	onUndo: (c: OwnerMemoryChange, label: string) => void;
	onPin: (topicId: string, versionId: string) => void;
}): ReactNode {
	const { t } = useTranslation();
	const head = changes[0] as OwnerMemoryChange;
	return (
		<ItemRow data-change-run={head.runId ?? head.id}>
			<p className="m-0 flex flex-wrap items-baseline gap-x-2 font-[550] text-fg text-sm">
				<span>{t(`memoryPage.owner.changes.by.${head.by}`)}</span>
				<span
					className="font-normal text-xs/normal text-muted tabular-nums"
					title={formatDateTime(head.at)}
				>
					{formatRelative(head.at)}
				</span>
				{changes.length > 1 && (
					<span className="font-normal text-xs/normal text-faint">
						{t("memoryPage.owner.changes.count", { count: changes.length })}
					</span>
				)}
			</p>
			<ul className="m-0 flex list-none flex-col gap-1 p-0">
				{changes.map((c) => (
					<ChangeLine
						key={c.id}
						change={c}
						busy={busy}
						onUndo={onUndo}
						onPin={onPin}
					/>
				))}
			</ul>
		</ItemRow>
	);
}

function ChangeLine({
	change: c,
	busy,
	onUndo,
	onPin,
}: {
	change: OwnerMemoryChange;
	busy: boolean;
	onUndo: (c: OwnerMemoryChange, label: string) => void;
	onPin: (topicId: string, versionId: string) => void;
}): ReactNode {
	const { t } = useTranslation();
	const subject = c.subject?.trim() || t("memoryPage.owner.changes.unnamed");
	const deleted = typeof c.after?.deleted === "number" ? c.after.deleted : 0;
	const label = t(`memoryPage.owner.changes.kind.${c.kind}`, {
		subject,
		count: deleted,
	});
	const pinFrom =
		c.kind === "topic_refreshed" &&
		c.topicId &&
		typeof c.before?.versionId === "string"
			? c.before.versionId
			: null;
	return (
		<li
			data-change={c.id}
			className="flex min-w-0 flex-wrap items-center gap-x-2 gap-y-1 text-xs/normal"
		>
			<Icon
				name={KIND_ICON[c.kind]}
				size={13}
				aria-hidden
				className="shrink-0 text-faint"
			/>
			<span
				className={`min-w-0 flex-1 break-words ${c.undoneAt !== undefined ? "text-faint line-through" : "text-fg"}`}
			>
				{label}
			</span>
			<span className="ml-auto flex shrink-0 flex-wrap items-center gap-1.5">
				{c.undoneAt !== undefined ? (
					<Badge>
						{t("memoryPage.owner.changes.undone", {
							when: formatRelative(c.undoneAt),
						})}
					</Badge>
				) : c.undoable ? (
					<Button
						size="sm"
						variant="ghost"
						icon="undo"
						pending={busy}
						onClick={() => onUndo(c, label)}
					>
						{t("memoryPage.owner.changes.undo")}
					</Button>
				) : (
					<span data-change-why="" className="text-faint">
						{t(`memoryPage.owner.changes.why.${notUndoableReason(c)}`)}
					</span>
				)}
				{pinFrom && c.topicId && (
					<Button
						size="sm"
						variant="ghost"
						icon="pin"
						pending={busy}
						onClick={() => c.topicId && onPin(c.topicId, pinFrom)}
					>
						{t("memoryPage.owner.changes.pinBefore")}
					</Button>
				)}
			</span>
		</li>
	);
}
