/**
 * 「全部删除」确认框里的名单：会丢哪些没推送的代码，环境里已经没有的排在前面并标出来。
 * 读得慢不挡着按钮；读不到时只写后果。
 */
import { useQuery } from "@tanstack/react-query";
import type { ReactNode } from "react";
import { useTranslation } from "react-i18next";
import { api, type Schemas, unwrap } from "../../../api/client";
import { ThreadFace } from "../../../components/rail/thread-face";
import { Badge } from "../../../components/ui/data";
import { Icon } from "../../../components/ui/icons";
import { Skeleton } from "../../../components/ui/QueryState";
import { formatRelative } from "../../../lib/format";

function Row({ item }: { item: Schemas["KeptCodeItem"] }): ReactNode {
	const { t } = useTranslation();
	const counts = (
		[
			[item.commitCount, "keptCode.commits"],
			[item.changeCount, "keptCode.changes"],
		] as const
	)
		.filter(([n]) => n)
		.map(([count, k]) => t(k, { count }))
		.join(t("keptCode.separator"));
	const unread = item.commitCount === undefined;
	return (
		<li className="grid grid-cols-[auto_minmax(0,1fr)_auto] items-center gap-x-2.5 py-2 not-first:border-border not-first:border-t">
			{item.thread ? (
				<ThreadFace thread={item.thread} size={30} />
			) : (
				<span className="grid size-[30px] place-items-center rounded-xs bg-raised text-muted">
					<Icon name="archive" size={15} aria-hidden />
				</span>
			)}
			<div className="min-w-0">
				<p className="truncate font-medium text-sm">
					{item.thread?.title || item.path}
				</p>
				<p className="truncate text-muted text-xs">
					<code className="font-mono">{item.branch ?? item.path}</code>
					{t("keptCode.comma")}
					{unread ? t("keptCode.unreadable") : counts || t("keptCode.refsOnly")}
				</p>
			</div>
			<div className="flex flex-col items-end gap-0.5 text-muted text-xs">
				{item.onlyCopy && <Badge tone="warn">{t("keptCode.onlyCopy")}</Badge>}
				<span>{formatRelative(item.savedAt)}</span>
			</div>
		</li>
	);
}

export function KeptCodeList({
	projectId,
	count,
}: {
	projectId: string;
	/** 已知有几份：还没读到时按它占位 */
	count: number;
}): ReactNode {
	const { t } = useTranslation();
	const list = useQuery({
		queryKey: ["projects", projectId, "kept-code", "list"],
		queryFn: () =>
			unwrap(
				api.GET("/api/v1/projects/{id}/kept-code/list", {
					params: { path: { id: projectId } },
				}),
			),
		// 每次打开都重新读：上一次看过之后可能又存了
		gcTime: 0,
		retry: false,
	});
	const items = list.data?.items;
	return (
		<div className="flex flex-col gap-3" data-testid="kept-code-list">
			{!list.isError && (
				<ul className="max-h-[min(20rem,40dvh)] overflow-y-auto overscroll-contain rounded-md border border-border bg-inset px-3">
					{items ? (
						items.map((x) => <Row key={x.id} item={x} />)
					) : (
						<li className="py-2">
							<Skeleton variant="rows" count={Math.min(count, 3)} />
						</li>
					)}
					{!!list.data?.more && (
						<li className="border-border border-t py-2 text-muted text-xs">
							{t("keptCode.listMore", { count: list.data.more })}
						</li>
					)}
				</ul>
			)}
			<p className="text-muted text-sm">
				{t(
					list.isError
						? "keptCode.deleteAllBody"
						: items?.some((x) => x.onlyCopy)
							? "keptCode.listBodyOnly"
							: "keptCode.listBody",
				)}
			</p>
		</div>
	);
}
