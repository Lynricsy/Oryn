/**
 * 主题的「历史版本」（M49，`GET owner-memory/topics/{id}/versions`、`PUT …/pin`）：主题行里的按钮打开。
 * - 刷新前、以及读到新内容时，各在本地存一版（每个主题留 8 版、60 天），新的在前。
 * - 「固定为注入内容」：之后注入「关于主人」用这一版，Hindsight 里的主题照常刷新；有了新版也不换，只提示「有新版」。
 *   「取消固定」回到用当前内容。
 * - 底线：任何遗忘或失效之后全部版本的正文都会清除（旧版里可能还留着刚遗忘的事），固定随之取消；
 *   清除过的版本写「遗忘后已清除」，不能再固定（409 `version_purged`）。
 */
import { type ReactNode, useState } from "react";
import { useTranslation } from "react-i18next";
import {
	type OwnerMemoryTopic,
	type OwnerMemoryTopicVersion,
	useOwnerMemoryTopicVersions,
	usePinOwnerMemoryTopicVersion,
} from "../../../../api/owner-memory-queries";
import { Badge, Callout } from "../../../../components/ui/data";
import { Button, Dialog } from "../../../../components/ui/primitives";
import { Skeleton } from "../../../../components/ui/QueryState";
import { formatDateTime } from "../../../../lib/format";
import { MemoryError } from "./errors";

export function TopicVersionsDialog({
	topic,
	onClose,
}: {
	topic: OwnerMemoryTopic;
	onClose: () => void;
}): ReactNode {
	const { t } = useTranslation();
	const q = useOwnerMemoryTopicVersions(topic.id, true);
	const pin = usePinOwnerMemoryTopicVersion();
	const items = q.data?.items ?? [];
	const pinned = q.data?.pinnedVersionId ?? topic.pinnedVersionId;
	return (
		<Dialog
			open
			wide
			wrapTitle
			onClose={onClose}
			title={t("memoryPage.owner.versions.title", { name: topic.name })}
			footer={
				<Button variant="ghost" onClick={onClose}>
					{t("common.close")}
				</Button>
			}
		>
			<div data-testid="topic-versions" className="flex flex-col gap-3">
				<p className="m-0 text-muted text-xs leading-normal">
					{t("memoryPage.owner.versions.hint")}
				</p>
				{pinned && topic.newerThanPin && (
					<Callout tone="warn" icon="pin" role="status">
						{t("memoryPage.owner.versions.newer")}
					</Callout>
				)}
				<MemoryError step="ownerLoadVersions" query={q} />
				{q.isPending ? (
					<Skeleton variant="rows" />
				) : q.isLoadingError ? null : items.length === 0 ? (
					<p className="m-0 rounded-md bg-inset px-3 py-2.5 text-faint text-sm">
						{t("memoryPage.owner.versions.empty")}
					</p>
				) : (
					<ul className="m-0 flex list-none flex-col gap-2 p-0">
						{items.map((v) => (
							<VersionItem
								key={v.id}
								version={v}
								pinned={v.pinned || v.id === pinned}
								busy={pin.isPending}
								onPin={(versionId) =>
									pin.mutate({ topicId: topic.id, versionId })
								}
							/>
						))}
					</ul>
				)}
				<MemoryError step="ownerPinVersion" error={pin.error} />
			</div>
		</Dialog>
	);
}

function VersionItem({
	version: v,
	pinned,
	busy,
	onPin,
}: {
	version: OwnerMemoryTopicVersion;
	pinned: boolean;
	busy: boolean;
	onPin: (versionId: string | null) => void;
}): ReactNode {
	const { t } = useTranslation();
	const [open, setOpen] = useState(false);
	const purged = v.content === undefined || v.purgedAt !== undefined;
	return (
		<li
			data-topic-version={v.id}
			className={`flex flex-col gap-1.5 rounded-md border px-3 py-2 ${pinned ? "border-border-strong" : "border-border"}`}
		>
			<div className="flex flex-wrap items-center gap-x-2 gap-y-1 text-xs/normal">
				<span className="font-[550] text-fg">
					{t(`memoryPage.owner.versions.source.${v.source}`)}
				</span>
				<span className="text-muted tabular-nums">
					{formatDateTime(v.capturedAt)}
				</span>
				{pinned && (
					<Badge icon="pin">{t("memoryPage.owner.versions.pinned")}</Badge>
				)}
				<span className="ml-auto flex shrink-0 items-center gap-1">
					{!purged && (
						<Button
							size="sm"
							variant="ghost"
							icon={open ? "chevronUp" : "chevronDown"}
							aria-expanded={open}
							onClick={() => setOpen(!open)}
						>
							{open
								? t("memoryPage.owner.topics.hideContent")
								: t("memoryPage.owner.topics.showContent")}
						</Button>
					)}
					{pinned ? (
						<Button
							size="sm"
							variant="ghost"
							pending={busy}
							onClick={() => onPin(null)}
						>
							{t("memoryPage.owner.versions.unpin")}
						</Button>
					) : (
						!purged && (
							<Button
								size="sm"
								icon="pin"
								pending={busy}
								onClick={() => onPin(v.id)}
							>
								{t("memoryPage.owner.versions.pin")}
							</Button>
						)
					)}
				</span>
			</div>
			{purged ? (
				<p data-version-purged="" className="m-0 text-xs/normal text-faint">
					{t("memoryPage.owner.versions.purged")}
				</p>
			) : (
				<p
					className={`m-0 whitespace-pre-wrap break-words rounded-md bg-inset px-3 py-2 text-sm ${open ? "" : "line-clamp-3"}`}
				>
					{v.content}
				</p>
			)}
		</li>
	);
}
