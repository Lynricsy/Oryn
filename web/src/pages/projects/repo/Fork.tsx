import type { ReactNode } from "react";
import { useTranslation } from "react-i18next";

const W = 300;
const H = 46;
const TOP = 11;
const BOTTOM = H - 10;
const DOTS_MAX = 9;

/** 提交数对应的横坐标：取对数，1 个与几十个都看得出长短。 */
const xOf = (n: number) =>
	46 + Math.min(1, Math.log10(n + 1) / 1.8) * (W - 108);

/** 分支从基线分出去的样子：上面一条是它多出来的提交，下面一条是基线后来又走了多少。 */
export function Fork({
	ahead,
	behind,
	base,
}: {
	ahead: number;
	behind: number;
	base: string;
}): ReactNode {
	const { t } = useTranslation();
	const xa = xOf(ahead);
	const xb = xOf(behind);
	const dots = Math.min(ahead, DOTS_MAX);
	const label = t("projectRepo.branches.diverged", { base, ahead, behind });
	const name = base.length > 12 ? `${base.slice(0, 11)}…` : base;
	return (
		<svg
			viewBox={`0 0 ${W} ${H}`}
			width={W}
			height={H}
			role="img"
			aria-label={label}
			className="max-w-full overflow-visible"
		>
			<title>{label}</title>
			<path
				d={`M0 ${BOTTOM}H${xb}`}
				className="fill-none stroke-2 stroke-border-strong"
			/>
			<circle cx={18} cy={BOTTOM} r={3} className="fill-faint" />
			<circle cx={xb} cy={BOTTOM} r={4} className="fill-faint" />
			<text
				x={xb + 10}
				y={BOTTOM + 4}
				className="fill-faint text-[11.5px] tabular-nums"
			>
				{behind > 0 ? `${name} +${behind}` : name}
			</text>
			{ahead > 0 && (
				<>
					<path
						d={`M18 ${BOTTOM}C32 ${BOTTOM} 26 ${TOP} 44 ${TOP}H${xa}`}
						className="fill-none stroke-2 stroke-accent"
						strokeLinecap="round"
					/>
					{Array.from({ length: dots }, (_, i) => {
						const x = dots === 1 ? xa : 46 + ((xa - 46) * i) / (dots - 1);
						return (
							<circle
								key={x}
								cx={x}
								cy={TOP}
								r={i === dots - 1 ? 4.5 : 2.5}
								className="fill-accent"
							/>
						);
					})}
					<text
						x={xa + 10}
						y={TOP + 4}
						className="fill-accent-ink font-semibold text-xs tabular-nums"
					>
						+{ahead}
					</text>
				</>
			)}
		</svg>
	);
}
