/** 项目主页的「N 个 PR 开着」：本项目没归档的线程关联的、还开着的 PR（同一个只算一次），CI 没过的在前。点一行去那条线程。 */
import { type ReactNode, useMemo, useState } from "react";
import { useTranslation } from "react-i18next";
import { Link } from "react-router";
import type { Project, Schemas, Thread } from "../../../api/client";
import { Badge, Card, type Tone } from "../../../components/ui/data";
import { promptedAt } from "../../../lib/inbox";
import { isCoordinatorThread } from "../../../lib/thread-kind";
import { parseTitleCard } from "../../../lib/title";
import { useIndex } from "../../../state/stores";
import { MoreRow } from "./MoreRow";

const ROWS = 5;

type Pull = Schemas["ThreadPull"];

const TONE = {
	failure: "err",
	pending: "neutral",
	success: "ok",
} as const satisfies Record<NonNullable<Pull["checks"]>, Tone>;
const RANK = { failure: 0, pending: 1, success: 2 } as const;
const rank = (p: Pull) => (p.checks ? RANK[p.checks] : 3);

function openPulls(
	threads: Readonly<Record<string, Thread>>,
	projectId: string,
): { pull: Pull; thread: Thread }[] {
	const seen = new Map<string, { pull: Pull; thread: Thread }>();
	for (const thread of Object.values(threads)) {
		if (
			thread.projectId !== projectId ||
			thread.archivedAt ||
			isCoordinatorThread(thread)
		)
			continue;
		for (const pull of thread.pulls ?? []) {
			if (pull.state !== "open") continue;
			const key = `${pull.repo}#${pull.number}`;
			const old = seen.get(key);
			// 几条线程挂着同一个 PR：去最近说过话的那条
			if (!old || promptedAt(thread) > promptedAt(old.thread))
				seen.set(key, { pull, thread });
		}
	}
	return [...seen.values()].sort(
		(a, b) =>
			rank(a.pull) - rank(b.pull) ||
			promptedAt(b.thread) - promptedAt(a.thread),
	);
}

export function PullsCard({ project }: { project: Project }): ReactNode {
	const { t } = useTranslation();
	const threads = useIndex((s) => s.threads);
	const pulls = useMemo(
		() => openPulls(threads, project.id),
		[threads, project.id],
	);
	const [all, setAll] = useState(false);
	if (pulls.length === 0) return null;
	const shown = all || pulls.length <= ROWS + 1 ? pulls : pulls.slice(0, ROWS);
	return (
		<div data-testid="project-pulls">
			<Card
				title={t("projectHome.pulls", { count: pulls.length })}
				icon="pullRequest"
			>
				<ul className="-mx-2">
					{shown.map(({ pull, thread }) => (
						<li key={`${pull.repo}#${pull.number}`}>
							<Link
								to={`/t/${thread.id}`}
								title={parseTitleCard(thread.title).text}
								className="flex min-h-12 items-center gap-2.5 rounded-md px-2 py-1 transition-colors duration-150 hover:bg-hover active:bg-active"
							>
								<span className="flex min-w-0 flex-1 flex-col">
									<span className="truncate text-sm">{pull.title}</span>
									<span className="truncate text-faint text-xs tabular-nums">
										{pull.repo.slice(pull.repo.lastIndexOf("/") + 1)} #
										{pull.number}
									</span>
								</span>
								{pull.draft && <Badge>{t("thread.pr.state.draft")}</Badge>}
								{pull.checks && (
									<Badge tone={TONE[pull.checks]}>
										{t(`thread.pr.checks.${pull.checks}`)}
									</Badge>
								)}
							</Link>
						</li>
					))}
				</ul>
				{shown.length < pulls.length && (
					<div className="-mx-2">
						<MoreRow onClick={() => setAll(true)}>
							{t("projectHome.more", { count: pulls.length - shown.length })}
						</MoreRow>
					</div>
				)}
			</Card>
		</div>
	);
}
