/** 入口卡上的额度圆环：外圈是最急的那个额度，内圈是同一账号的下一个；中间是品牌标志，下面是外圈用了多少。 */
import type { ReactNode } from "react";
import { ModelLogo } from "../../ui/ModelLogo";
import { urgency } from "./quota";
import type { QuotaRow, QuotaView } from "./useQuota";

const color = (w: QuotaRow) =>
	w.outlook.kind === "out"
		? "var(--bad)"
		: w.outlook.kind === "early"
			? "var(--caution)"
			: "var(--viz-1)";

function Ring({ w, r, width }: { w: QuotaRow; r: number; width: number }) {
	const len = 2 * Math.PI * r;
	const used = w.outlook.kind === "reset" ? 0 : Math.min(1, w.used ?? 0);
	return (
		<>
			<circle r={r} stroke="var(--stats-track)" strokeWidth={width} />
			{used > 0 && (
				<circle
					r={r}
					stroke={color(w)}
					strokeWidth={width}
					strokeLinecap="round"
					strokeDasharray={`${Math.max(used * len, 0.5)} ${len}`}
					transform="rotate(-90)"
					className="transition-[stroke-dasharray] duration-500"
				/>
			)}
		</>
	);
}

export function Rings({ accounts }: { accounts: QuotaView[] }): ReactNode {
	return (
		<span aria-hidden className="flex shrink-0 items-center gap-3">
			{accounts.map((a) => {
				const [outer, inner] = a.windows
					.filter((w) => w.used !== undefined)
					.toSorted(
						(x, y) => urgency(y.outlook, y.used) - urgency(x.outlook, x.used),
					);
				if (!outer) return null;
				return (
					<span key={a.key} className="flex flex-col items-center gap-0.5">
						<span className="relative grid size-11 place-items-center">
							<svg
								aria-hidden
								viewBox="-22 -22 44 44"
								fill="none"
								className="absolute inset-0"
							>
								<Ring w={outer} r={19.5} width={3.5} />
								{inner && <Ring w={inner} r={14.5} width={2.5} />}
							</svg>
							<ModelLogo provider={a.logo} size={14} />
						</span>
						<span className="text-[11px] text-faint">
							{outer.outlook.kind === "reset"
								? "–"
								: `${Math.round(Math.min(1, outer.used ?? 0) * 100)}%`}
						</span>
					</span>
				);
			})}
		</span>
	);
}
