/** 选中的格子对应的合入；没选时是这段时间里改动最大的几次。 */
import { type ReactNode, useMemo, useState } from "react";
import { useTranslation } from "react-i18next";
import { IconButton } from "../../../../components/ui/primitives";
import { formatCount } from "../../../../lib/format";
import { useAnalysis } from "./context";
import type { Picked } from "./HeatMap";
import { useColumnNames } from "./labels";
import { type Heat, LOOSE, type Range, sizeIn } from "./model";
import { Block, MergeRow, MORE } from "./parts";

const FIRST = 7;
const MOST = 60;
/** 从主线并回来的合入不是谁做的改动 */
const SYNC_RE =
	/^(合入|并入|merge( (remote-tracking )?branch)?)\s+['"]?(origin\/)?(main|master)(?![\w-])/i;

export function PickedMerges({
	heat,
	range,
	picked,
	onClear,
}: {
	heat: Heat;
	range: Range;
	picked: Picked;
	onClear: () => void;
}): ReactNode {
	const { t } = useTranslation();
	const { model, at, cols } = useAnalysis();
	const names = useColumnNames(range);
	const [more, setMore] = useState(false);
	const { row, day } = picked;
	const on = row !== null || day !== null;
	const items = useMemo(() => {
		const r = heat.rows.find((x) => x.name === row);
		const from = !on
			? [...heat.all.values()]
			: row === null
				? [heat.all.get(day ?? "")]
				: [day ? r?.at.get(day) : r?.total];
		const list = from
			.flatMap((c) => c?.merges ?? [])
			.map((merge) => ({
				merge,
				...sizeIn(model, merge, at, row ?? undefined),
			}));
		return on
			? list
			: list
					.filter((x) => !SYNC_RE.test(x.merge.title.title))
					.sort((a, b) => b.add + b.del - a.add - a.del);
	}, [heat, on, row, day, model, at]);
	const col = cols.find((c) => c.key === day);
	const title = !on
		? t("projectRepo.analysis.biggest")
		: row === null
			? t("projectRepo.analysis.everything")
			: row === LOOSE
				? t("projectRepo.analysis.loose")
				: row;
	const shown = items.slice(0, more ? MOST : FIRST);
	return (
		<Block
			testId="analysis-merges"
			title={title}
			note={
				on && (
					<>
						{col && <span className="mr-2">{names.full(col)}</span>}
						{t("projectRepo.analysis.times", {
							count: items.length,
							n: formatCount(items.length),
						})}
					</>
				)
			}
			actions={
				on && (
					<IconButton
						icon="close"
						box="xs"
						label={t("projectRepo.analysis.clear")}
						onClick={onClear}
					/>
				)
			}
		>
			<ul>
				{shown.map((x) => (
					<MergeRow
						key={x.merge.commit.sha}
						merge={x.merge}
						add={x.add}
						del={x.del}
					/>
				))}
			</ul>
			{items.length > FIRST && !more && (
				<button type="button" className={MORE} onClick={() => setMore(true)}>
					{t("projectRepo.analysis.moreTimes", {
						count: Math.min(items.length, MOST) - FIRST,
					})}
				</button>
			)}
		</Block>
	);
}
