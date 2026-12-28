/** 没进名单的分支：为什么留下、各有哪些。默认收着。 */
import { type ReactNode, useState } from "react";
import { useTranslation } from "react-i18next";
import { Link } from "react-router";
import type { Schemas } from "../../../../api/client";
import { Icon } from "../../../../components/ui/icons";
import { Button } from "../../../../components/ui/primitives";

export type KeptGroup = Schemas["ProjectRepoKeptBranches"];

export function useKeptText(base: string): (reason: string) => string {
	const { t } = useTranslation();
	return (reason) =>
		t(`projectRepo.clean.kept.${reason as KeptGroup["reason"]}`, { base });
}

const TOGGLE =
	"flex min-h-8 items-center gap-1.5 rounded-md text-muted text-xs transition-colors duration-150 hover:text-fg pointer-coarse:min-h-10";

export function Caret({ open }: { open: boolean }): ReactNode {
	return (
		<Icon
			name="chevronRight"
			size={12}
			aria-hidden
			className={`shrink-0 transition-transform duration-150 ${open ? "rotate-90" : ""}`}
		/>
	);
}

/** 重新查一遍；放在「说不准有没有线程在用」旁边 */
interface Retry {
	pending: boolean;
	onRetry: () => void;
}

function Group({
	group,
	base,
	retry,
}: {
	group: KeptGroup;
	base: string;
	retry?: Retry;
}): ReactNode {
	const { t } = useTranslation();
	const [open, setOpen] = useState(false);
	const text = useKeptText(base);
	return (
		<li>
			<div className="relative flex items-center gap-2">
				<button
					type="button"
					aria-expanded={open}
					onClick={() => setOpen(!open)}
					className={`${TOGGLE} min-w-0 text-left after:absolute after:inset-0`}
				>
					<Caret open={open} />
					{text(group.reason)}
				</button>
				{retry && (
					<Button
						size="sm"
						variant="ghost"
						icon="refresh"
						className="z-10 shrink-0"
						pending={retry.pending}
						onClick={retry.onRetry}
					>
						{t("projectRepo.clean.retry")}
					</Button>
				)}
				<span className="ml-auto text-faint text-xs tabular-nums">
					{group.branches.length}
				</span>
			</div>
			{open && (
				<ul className="clean-in mb-1.5 ml-[5px] border-border border-l pl-3.5">
					{group.branches.map((b) => (
						<li
							key={b.name}
							className="flex min-h-7 items-center gap-3 text-xs pointer-coarse:min-h-9"
						>
							<code className="min-w-0 flex-1 truncate" title={b.name}>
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
					))}
				</ul>
			)}
		</li>
	);
}

export function Kept({
	groups,
	base,
	open: first = false,
	retry,
}: {
	groups: readonly KeptGroup[];
	base: string;
	open?: boolean;
	retry?: Retry;
}): ReactNode {
	const { t } = useTranslation();
	const [open, setOpen] = useState(first);
	const count = groups.reduce((n, g) => n + g.branches.length, 0);
	if (count === 0) return null;
	return (
		<section
			data-testid="clean-kept"
			className="border-border border-t px-4 pt-1.5 pb-3"
		>
			<button
				type="button"
				aria-expanded={open}
				onClick={() => setOpen(!open)}
				className={TOGGLE}
			>
				<Caret open={open} />
				{t("projectRepo.clean.keptTotal", { count })}
			</button>
			{open && (
				<ul className="clean-in pl-4">
					{groups.map((g) => (
						<Group
							key={g.reason}
							group={g}
							base={base}
							retry={g.reason === "unsure" ? retry : undefined}
						/>
					))}
				</ul>
			)}
		</section>
	);
}
