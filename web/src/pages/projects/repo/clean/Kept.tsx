/** 没进名单的分支：为什么留下、各有哪些。默认收着。 */
import { type ReactNode, useState } from "react";
import { useTranslation } from "react-i18next";
import { Link } from "react-router";
import type { Schemas } from "../../../../api/client";
import { Icon } from "../../../../components/ui/icons";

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

function Group({ group, base }: { group: KeptGroup; base: string }): ReactNode {
	const [open, setOpen] = useState(false);
	const text = useKeptText(base);
	return (
		<li>
			<button
				type="button"
				aria-expanded={open}
				onClick={() => setOpen(!open)}
				className={`${TOGGLE} w-full text-left`}
			>
				<Caret open={open} />
				<span className="flex-1">{text(group.reason)}</span>
				<span className="text-faint tabular-nums">{group.branches.length}</span>
			</button>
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
}: {
	groups: readonly KeptGroup[];
	base: string;
	open?: boolean;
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
						<Group key={g.reason} group={g} base={base} />
					))}
				</ul>
			)}
		</section>
	);
}
