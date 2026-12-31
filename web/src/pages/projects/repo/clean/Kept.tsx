/** 没进名单的分支：左边写为什么留下，右边直接列出是哪些。 */
import type { ReactNode } from "react";
import { useTranslation } from "react-i18next";
import { Link } from "react-router";
import type { Schemas } from "../../../../api/client";
import { Icon } from "../../../../components/ui/icons";
import { Button } from "../../../../components/ui/primitives";
import { Few } from "./Few";

export type KeptGroup = Schemas["ProjectRepoKeptBranches"];

export function useKeptText(base: string): (reason: string) => string {
	const { t } = useTranslation();
	return (reason) =>
		t(`projectRepo.clean.kept.${reason as KeptGroup["reason"]}`, { base });
}

export function Kept({
	groups,
	base,
	retry,
}: {
	groups: readonly KeptGroup[];
	base: string;
	/** 重新查一遍；放在「说不准有没有线程在用」旁边 */
	retry?: { pending: boolean; onRetry: () => void };
}): ReactNode {
	const { t } = useTranslation();
	const text = useKeptText(base);
	const count = groups.reduce((n, g) => n + g.branches.length, 0);
	if (count === 0) return null;
	return (
		<section
			data-testid="clean-kept"
			className="border-border border-t px-4 pt-3 pb-4"
		>
			<h3 className="font-medium text-sm">
				{t("projectRepo.clean.keptTotal", { count })}
			</h3>
			<dl className="mt-1 text-xs">
				{groups.map((g) => (
					<div
						key={g.reason}
						className="gap-x-4 py-1 sm:grid sm:grid-cols-[14rem_minmax(0,1fr)]"
					>
						<dt className="flex min-h-7 items-center gap-2 self-start text-muted">
							{text(g.reason)}
							{g.branches.length > 1 && (
								<span className="text-faint tabular-nums">
									{g.branches.length}
								</span>
							)}
							{retry && g.reason === "unsure" && (
								<Button
									size="sm"
									variant="ghost"
									icon="refresh"
									className="shrink-0"
									pending={retry.pending}
									onClick={retry.onRetry}
								>
									{t("projectRepo.clean.retry")}
								</Button>
							)}
						</dt>
						<dd className="min-w-0">
							<ul>
								<Few items={g.branches}>
									{(b) => (
										<li
											key={b.name}
											className="flex min-h-7 items-center gap-3 pointer-coarse:min-h-9"
										>
											<code
												className="min-w-0 flex-1 truncate sm:max-w-72"
												title={b.name}
											>
												{b.name}
											</code>
											{b.thread && (
												<Link
													to={`/t/${b.thread.id}`}
													title={b.thread.title}
													className="inline-flex min-h-7 min-w-0 max-w-1/2 items-center gap-1 text-accent-ink hover:underline pointer-coarse:min-h-9"
												>
													<Icon
														name="message"
														size={12}
														aria-hidden
														className="shrink-0"
													/>
													<span className="truncate">{b.thread.title}</span>
												</Link>
											)}
										</li>
									)}
								</Few>
							</ul>
						</dd>
					</div>
				))}
			</dl>
		</section>
	);
}
