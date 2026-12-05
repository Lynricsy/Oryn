/**
 * 事项 chip（M49）：编号 + 标题，点了打开事项对话框（主线页里改 `?item=N`，别处走 `/items/N`，见 `item-link.tsx`）。
 * 标题优先用调用方给的（`item_add` 的参数），否则只从已缓存的事项与列表里找，不为 chip 单独发请求
 * （转录里可能有很多条，分享页也会渲染转录）；找不到只写编号。
 */
import { useQueryClient } from "@tanstack/react-query";
import type { ReactNode } from "react";
import { Link } from "react-router";
import { type WorkItem, workItemKeys } from "../../api/workitem-queries";
import { Icon } from "../ui/icons";
import { useWorkItemLink } from "./item-link";

/** 已缓存的事项 n 的标题；没有时为空串。 */
function useCachedTitle(n: number): string {
	const qc = useQueryClient();
	const one = qc.getQueryData<WorkItem>(workItemKeys.item(n));
	if (one) return one.title;
	for (const [, data] of qc.getQueriesData<{ items: WorkItem[] }>({
		queryKey: workItemKeys.lists,
	})) {
		const hit = data?.items.find((it) => it.number === n);
		if (hit) return hit.title;
	}
	return "";
}

export function WorkItemChip({
	number,
	title = "",
	className = "",
}: {
	number: number;
	/** 已知的标题（不给时从缓存里找） */
	title?: string;
	/** chip 外形（活动行与右栏各自给） */
	className?: string;
}): ReactNode {
	const link = useWorkItemLink(number);
	const cached = useCachedTitle(number);
	const name = title || cached;
	return (
		<Link
			{...link}
			data-work-item-chip={number}
			title={name ? `#${number} ${name}` : `#${number}`}
			className={className}
		>
			<Icon
				name="target"
				size={12}
				aria-hidden
				className="shrink-0 text-faint"
			/>
			<span className="shrink-0 tabular-nums">#{number}</span>
			{name && <span className="min-w-0 truncate">{name}</span>}
		</Link>
	);
}
