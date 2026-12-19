/**
 * 事项 chip（M49）：状态图标（实时）+ 事项图标 + 编号 + 标题，点了打开事项对话框（主线页里改 `?item=N`，别处走 `/items/N`，
 * 见 `item-link.tsx`）。外形与线程 chip（`ThreadChip`）相同，两者在正文里并排时一致。
 * 事项按编号读（`useWorkItem`）：`work_items.changed` 让查询失效，状态与标题随之更新；读到之前用调用方给的标题（链接文字），
 * 没有就只写编号。
 */
import type { ReactNode } from "react";
import { useTranslation } from "react-i18next";
import { Link } from "react-router";
import { useWorkItem } from "../../api/workitem-queries";
import type { TileTone } from "../assistant/side-parts";
import { CardGlyph } from "../layout/pane-parts";
import { LINK_CHIP } from "../transcript/ActivityLine";
import { Icon } from "../ui/icons";
import { useWorkItemLink } from "./item-link";
import { itemStatusTile, linkSummary, staleDays } from "./work-item-view";

/** 状态图标的着色（同右栏图标块的色调，只给字形上色）。 */
const TONE_TEXT: Record<TileTone, string> = {
	neutral: "text-muted",
	accent: "text-accent-ink",
	warn: "text-warn-ink",
	err: "text-err",
	faint: "text-faint",
};

export function WorkItemChip({
	number,
	title = "",
	className = LINK_CHIP,
}: {
	number: number;
	/** 读到事项之前的标题（链接文字） */
	title?: string;
	className?: string;
}): ReactNode {
	const { t } = useTranslation();
	const link = useWorkItemLink(number);
	const { data: item } = useWorkItem(number);
	const name = item?.title || title;
	const tile = item
		? itemStatusTile(item, linkSummary(item), staleDays(item, Date.now()))
		: undefined;
	const closed = item?.status === "done" || item?.status === "canceled";
	return (
		<Link
			{...link}
			data-work-item-chip={number}
			data-status={item?.status}
			title={name ? `#${number} ${name}` : `#${number}`}
			className={className}
		>
			{item && tile && (
				<span
					role="img"
					aria-label={
						item.needsYou
							? t("workItems.needsYou")
							: t(`workItems.status.${item.status}`)
					}
					className={`inline-flex shrink-0 ${TONE_TEXT[tile.tone]}`}
				>
					<Icon name={tile.icon} size={12} aria-hidden />
				</span>
			)}
			{item?.icon ? (
				<CardGlyph icon={item.icon} />
			) : (
				<Icon
					name="target"
					size={12}
					aria-hidden
					className="shrink-0 text-faint"
				/>
			)}
			<span className="shrink-0 text-faint tabular-nums">#{number}</span>
			{name && (
				<span
					className={`min-w-0 truncate ${item?.status === "canceled" ? "line-through decoration-faint" : ""} ${closed ? "text-muted" : ""}`}
				>
					{name}
				</span>
			)}
		</Link>
	);
}
