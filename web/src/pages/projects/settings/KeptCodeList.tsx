/**
 * 「全部删除」确认框里的名单：会丢哪些没推送的代码，环境里已经没有的排在前面并标出来。
 * 读得慢不挡着按钮，所以高度一开始就按份数占好，读完、读不到时按钮都不挪；没读完之前按最重的写。
 */
import { useQuery } from "@tanstack/react-query";
import type { ReactNode } from "react";
import { useTranslation } from "react-i18next";
import { api, type Schemas, unwrap } from "../../../api/client";
import { ThreadFace } from "../../../components/rail/thread-face";
import { Badge } from "../../../components/ui/data";
import { Icon } from "../../../components/ui/icons";
import { formatRelative } from "../../../lib/format";
import { parseTitleCard } from "../../../lib/title";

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
		<li className="grid grid-cols-[auto_minmax(0,1fr)_auto] h-14 items-center gap-x-2.5 not-first:border-border not-first:border-t">
			{item.thread ? (
				<ThreadFace thread={item.thread} size={30} />
			) : (
				<span className="grid size-[30px] place-items-center rounded-xs bg-raised text-muted">
					<Icon name="archive" size={15} aria-hidden />
				</span>
			)}
			<div className="min-w-0">
				<p className="truncate font-medium text-sm">
					{item.thread
						? parseTitleCard(item.thread.title).text || t("thread.untitled")
						: item.path}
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

/** 服务端至多列这么多份 */
const LIST_MAX = 50;
const BODIES = [
	"keptCode.listBody",
	"keptCode.listBodyOnly",
	"keptCode.listBodyMixed",
	"keptCode.deleteAllBody",
] as const;

export function KeptCodeList({
	projectId,
	count,
}: {
	projectId: string;
	/** 已知有几份：高度按它占好 */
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
	const { items, more = 0, moreOnlyCopy = 0 } = list.data ?? {};
	const shownOnly = items?.filter((x) => x.onlyCopy).length ?? 0;
	// 没读完按最重的写；读出来是空的（刚在别处删掉了）就没有后果可写
	let body: (typeof BODIES)[number] | undefined = "keptCode.listBodyMixed";
	if (list.isError) body = "keptCode.deleteAllBody";
	else if (items?.length === 0) body = undefined;
	else if (items && shownOnly === items.length && moreOnlyCopy === more)
		body = "keptCode.listBodyOnly";
	else if (items && shownOnly + moreOnlyCopy === 0) body = "keptCode.listBody";
	const rows = count > LIST_MAX ? LIST_MAX + 1 : count;
	return (
		<div className="flex flex-col gap-3" data-testid="kept-code-list">
			<div
				className="overflow-y-auto overscroll-contain rounded-md border border-border bg-inset px-3"
				style={{
					height: `min(calc(${rows} * 3.5rem + 2px), 20rem, 40dvh, var(--dialog-room))`,
				}}
			>
				{list.isError || items?.length === 0 ? (
					<p className="grid h-full place-items-center text-muted text-sm">
						{t(list.isError ? "keptCode.listFailed" : "keptCode.listEmpty")}
					</p>
				) : (
					<ul aria-busy={!items}>
						{items
							? items.map((x) => <Row key={x.id} item={x} />)
							: Array.from({ length: Math.min(rows, 6) }, (_, i) => (
									<li
										// biome-ignore lint/suspicious/noArrayIndexKey: 占位行没有别的标识
										key={i}
										aria-hidden
										className="flex h-14 items-center gap-2.5 not-first:border-border not-first:border-t"
									>
										<span className="skeleton size-[30px] rounded-xs" />
										<span className="flex flex-1 flex-col gap-2">
											<span className="skeleton h-3 w-3/5 rounded" />
											<span className="skeleton h-3 w-2/5 rounded" />
										</span>
									</li>
								))}
						{more > 0 && (
							<li className="flex h-14 items-center border-border border-t text-muted text-xs">
								{moreOnlyCopy > 0
									? t("keptCode.listMoreOnly", {
											count: more,
											only: moreOnlyCopy,
										})
									: t("keptCode.listMore", { count: more })}
							</li>
						)}
					</ul>
				)}
			</div>
			{/* 几种说法叠在一格里，行数按最长的占 */}
			<div className="grid text-muted text-sm">
				{BODIES.map((k) => (
					<p
						key={k}
						className={`[grid-area:1/1] ${k === body ? "" : "invisible"}`}
						aria-hidden={k !== body}
					>
						{t(k)}
					</p>
				))}
			</div>
		</div>
	);
}
