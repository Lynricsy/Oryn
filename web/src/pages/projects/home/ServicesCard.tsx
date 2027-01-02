/**
 * 项目主页的「服务」（只读，M9.6 起）：本项目、未删除、非协调的 orb，按最近活动取前 12 台，列出各自上报的受管服务，
 * 出问题的在前、停了的在后。点一行去开它的那条线程；几条线程有同名服务时把线程标题也写上。
 * 服务列表就是 `GET orbs` 里各 orb 的 `services` 镜像（随 WS `orb` 消息更新），不另行请求、不唤醒 orb。没有服务时整张卡不渲染。
 */
import { type ReactNode, useState } from "react";
import { useTranslation } from "react-i18next";
import { Link } from "react-router";
import type { Project, Schemas } from "../../../api/client";
import { useOrbs } from "../../../api/queries";
import { Badge, Card, type Tone } from "../../../components/ui/data";
import { LoadError } from "../../../components/ui/QueryState";
import { parseTitleCard } from "../../../lib/title";
import { useIndex } from "../../../state/stores";
import { orbActivity } from "../project-orbs";
import { MoreRow } from "./MoreRow";

/** 服务卡最多汇总的 orb 数（按最近活动）。 */
const MAX_SERVICE_ORBS = 12;
const ROWS = 6;

const SERVICE_TONE: Record<Schemas["OrbServiceStatus"], Tone> = {
	running: "ok",
	starting: "warn",
	backoff: "warn",
	unhealthy: "err",
	failed: "err",
	stopped: "neutral",
};

const RANK: Record<Tone, number> = {
	err: 0,
	warn: 1,
	ok: 2,
	neutral: 3,
	accent: 3,
	frost: 3,
};

export function ServicesCard({ project }: { project: Project }): ReactNode {
	const { t } = useTranslation();
	const threads = useIndex((s) => s.threads);
	const q = useOrbs();
	const [all, setAll] = useState(false);
	const orbs = q.data?.orbs ?? [];
	const rows = orbs
		.filter((o) => o.projectId === project.id && !o.deletedAt && !o.coordinator)
		.sort((a, b) => orbActivity(b) - orbActivity(a))
		.slice(0, MAX_SERVICE_ORBS)
		.flatMap((o) =>
			(o.services ?? []).map((s) => ({
				key: `${o.id}/${s.name}`,
				service: s,
				threadId: s.threadId ?? o.threadIds[0],
			})),
		)
		.sort(
			(a, b) =>
				RANK[SERVICE_TONE[a.service.status]] -
				RANK[SERVICE_TONE[b.service.status]],
		);
	const names = new Map<string, number>();
	for (const { service: s } of rows)
		names.set(s.name, (names.get(s.name) ?? 0) + 1);
	const shown = all || rows.length <= ROWS + 1 ? rows : rows.slice(0, ROWS);
	// 没读到时不能当成「没有服务」把整张卡藏掉
	if (rows.length === 0 && !(q.error && !q.data)) return null;
	return (
		<div data-testid="project-services">
			<Card title={t("projectsPage.services")} icon="globe">
				<LoadError query={q} />
				<ul className="-mx-2">
					{shown.map(({ key, service, threadId }) => {
						const thread = threadId ? threads[threadId] : undefined;
						const title =
							(thread && parseTitleCard(thread.title).text) ||
							t("thread.untitled");
						const row = (
							<>
								<span className="min-w-0 max-w-[60%] shrink-0 truncate font-mono text-xs">
									{service.name}
								</span>
								<span className="min-w-0 flex-1 truncate text-faint text-xs">
									{(names.get(service.name) ?? 0) > 1 && title}
								</span>
								<Badge tone={SERVICE_TONE[service.status]}>
									{t(`services.status.${service.status}`)}
								</Badge>
							</>
						);
						const cls = "flex min-h-10 items-center gap-2 rounded-md px-2";
						return (
							<li key={key} data-testid="project-service">
								{threadId ? (
									<Link
										to={`/t/${threadId}`}
										title={title}
										className={`${cls} transition-colors duration-150 hover:bg-hover active:bg-active`}
									>
										{row}
									</Link>
								) : (
									<div className={cls}>{row}</div>
								)}
							</li>
						);
					})}
				</ul>
				{shown.length < rows.length && (
					<div className="-mx-2">
						<MoreRow onClick={() => setAll(true)}>
							{t("projectHome.more", { count: rows.length - shown.length })}
						</MoreRow>
					</div>
				)}
			</Card>
		</div>
	);
}
