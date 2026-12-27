/**
 * 本轮完整对比的主体（T02 第二阶段）：左边按仓库（主仓库、各关联仓库）列出回合首尾快照之间变了的文件，
 * 右边是所选文件的 diff（`FileDiff`，来源换成快照）。某个仓库没有快照时在它名下写明原因，不影响其它仓库。
 * 历史记录是只读的：有精确引用，没有行评论与「已看」（它们属于当前工作区的视图）。
 */
import { type ReactNode, useRef, useState } from "react";
import { useTranslation } from "react-i18next";
import { useWidthAtLeast } from "../files/hooks";
import { Badge, Callout } from "../ui/data";
import { Button, EmptyState } from "../ui/primitives";
import { EmptyLine, Skeleton } from "../ui/QueryState";
import { FileChangeLabel, FileDiff } from "./FileDiff";
import { type GitFileChange, STATUS_LETTER, STATUS_TONE } from "./git";
import { RUN_REVIEW_SPLIT_WIDTH } from "./RunReview";
import type { SnapshotRepo, TurnSnapshot } from "./turn-snapshot";
import { fileKey } from "./turn-undo";

const REFRESH = { n: 0, bg: false };

interface Picked {
	repo: SnapshotRepo;
	file: GitFileChange;
}

export function SnapshotReview({
	turn,
	snapshot,
	undone,
	file,
}: {
	turn: string;
	snapshot: TurnSnapshot;
	/** 打开时先看的文件；换一个文件打开时由调用方换 `key` 重挂。 */
	file?: { mount?: string; path: string };
	/** 撤回过这一轮时，已经撤掉的文件（键见 `fileKey`）。 */
	undone?: ReadonlySet<string>;
}): ReactNode {
	const { t } = useTranslation();
	const hostRef = useRef<HTMLDivElement>(null);
	const split = useWidthAtLeast(
		hostRef,
		RUN_REVIEW_SPLIT_WIDTH,
		RUN_REVIEW_SPLIT_WIDTH,
	);
	const [sel, setSel] = useState<{ mount?: string; path: string } | null>(
		file ?? null,
	);
	const { repos } = snapshot;
	const all = repos.flatMap((repo): Picked[] =>
		(repo.files ?? []).map((file) => ({ repo, file })),
	);
	const picked =
		all.find((p) => p.file.path === sel?.path && p.repo.mount === sel.mount) ??
		(split ? all[0] : undefined);

	const list = repos.map((repo) => (
		<section
			key={repo.mount ?? ""}
			aria-label={repo.label}
			data-snapshot-repo={repo.mount ?? ""}
			className="p-1.5 text-sm"
		>
			{repos.length > 1 && (
				<h3 className="truncate px-2 py-1 font-medium text-2xs text-muted">
					{repo.label}
				</h3>
			)}
			{repo.unavailable !== undefined ? (
				<div className="px-2 py-1 text-muted text-xs">
					<p>
						{t("runReview.compare.unavailable", { reason: repo.unavailable })}
					</p>
					{repo.retryable && (
						<Button
							size="sm"
							variant="ghost"
							icon="refresh"
							pending={snapshot.refreshing}
							onClick={snapshot.refresh}
						>
							{t("runReview.compare.refresh")}
						</Button>
					)}
				</div>
			) : repo.files === null ? (
				<div className="px-2 py-1">
					<Skeleton variant="text" />
				</div>
			) : repo.files.length === 0 ? (
				<div className="px-2">
					<EmptyLine>{t("runReview.compare.repoEmpty")}</EmptyLine>
				</div>
			) : (
				<ul>
					{repo.files.map((f) => (
						<li key={f.path} data-snapshot-file={f.path}>
							<button
								type="button"
								aria-current={picked?.file === f}
								className={`flex h-8 pointer-coarse:h-10 w-full min-w-0 items-center gap-2 rounded-md px-2 text-left transition-colors duration-150 ${picked?.file === f ? "bg-hover text-fg" : "hover:bg-hover/60"}`}
								onClick={() => setSel({ mount: repo.mount, path: f.path })}
							>
								<span
									role="img"
									aria-label={t(`changes.status.${f.status}`)}
									title={t(`changes.status.${f.status}`)}
									className={`inline-grid h-4 w-4 shrink-0 place-items-center rounded-xs font-mono font-semibold text-2xs ${STATUS_TONE[f.status]}`}
								>
									{STATUS_LETTER[f.status]}
								</span>
								<FileChangeLabel file={f} />
								{undone &&
									(undone.has(fileKey(repo.mount, f.path)) ? (
										<Badge>{t("turnUndo.undone")}</Badge>
									) : (
										<Badge tone="warn">{t("turnUndo.keptOne")}</Badge>
									))}
							</button>
						</li>
					))}
				</ul>
			)}
			{repo.truncated && (
				<Callout tone="neutral" icon="info">
					{t("runReview.compare.truncated")}
				</Callout>
			)}
		</section>
	));

	const detail = picked ? (
		<SnapshotFile
			key={`${picked.repo.mount ?? ""}\0${picked.file.path}`}
			turn={turn}
			snapshot={snapshot}
			picked={picked}
			onBack={split ? undefined : () => setSel(null)}
		/>
	) : (
		<div className="flex h-full items-center justify-center p-6">
			<EmptyState icon="diff" title={t("runReview.compare.pick")} />
		</div>
	);

	return (
		<div ref={hostRef} className="flex min-h-0 flex-1" data-snapshot-review="">
			{split ? (
				<>
					<div className="w-64 shrink-0 overflow-y-auto border-border border-r">
						{list}
					</div>
					<div className="min-w-0 flex-1">{detail}</div>
				</>
			) : picked ? (
				<div className="min-w-0 flex-1">{detail}</div>
			) : (
				<div className="min-w-0 flex-1 overflow-y-auto">{list}</div>
			)}
		</div>
	);
}

function SnapshotFile({
	turn,
	snapshot,
	picked: { repo, file },
	onBack,
}: {
	turn: string;
	snapshot: TurnSnapshot;
	picked: Picked;
	onBack?(): void;
}): ReactNode {
	const target = snapshot.target(repo);
	if (!target) return null;
	return (
		<FileDiff
			target={{ ...target, scope: { scope: "all" } }}
			file={file}
			refresh={REFRESH}
			onBack={onBack}
			source={{
				key: `turn:${turn}`,
				repo: repo.label,
				load: (f, signal, context) => snapshot.load(repo, f, signal, context),
			}}
		/>
	);
}
