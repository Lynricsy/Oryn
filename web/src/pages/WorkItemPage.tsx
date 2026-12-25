/**
 * `/items/:n`（M49）：事项的站内地址（消息里的事项 chip、早先 Bot 写的 `[#12 标题](/items/12)` 都指向它）。不另做事项页面：读出事项所属的 Bot，
 * 原地换成它的主线 `?item=N`，由主线页打开事项对话框。编号不对或已删除时显示「找不到」页，没读到时给重试。
 */
import type { ReactNode } from "react";
import { Navigate, useParams } from "react-router";
import { useWorkItem } from "../api/workitem-queries";
import { isMissing, NotFoundPage } from "../components/layout/NotFoundPage";
import { Sheet } from "../components/ui/data";
import { LoadError, Skeleton } from "../components/ui/QueryState";
import { ITEM_PARAM } from "../components/workitems/item-link";
import { botPath } from "../lib/bots";

export function WorkItemPage(): ReactNode {
	const { n = "" } = useParams();
	const valid = /^\d+$/.test(n);
	const item = useWorkItem(n, valid);
	if (item.data)
		return (
			<Navigate
				replace
				to={`${botPath(item.data.botId)}?${ITEM_PARAM}=${item.data.number}`}
			/>
		);
	if (valid && item.isPending)
		return (
			<Sheet inset className="h-full min-w-0 flex-1 p-6">
				<div
					data-testid="work-item-page"
					className="mx-auto w-full max-w-[var(--conv-max-w)]"
				>
					<Skeleton variant="rows" count={4} />
				</div>
			</Sheet>
		);
	if (!valid || isMissing(item.error)) return <NotFoundPage kind="item" />;
	return (
		<Sheet
			inset
			className="flex h-full min-w-0 flex-1 items-center justify-center p-6"
		>
			<LoadError query={item} />
		</Sheet>
	);
}
