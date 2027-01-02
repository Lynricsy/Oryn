/** 「现在」卡的快照按「节点加规格」合成一行（纯函数）：能不能直接启动、在不在做、下次什么时候更新，不用对着几张表看。 */
import type { Schemas } from "../../../api/client";

type Snapshot = Schemas["ProjectSnapshot"];
type Prebuild = Schemas["ProjectPrebuild"];

export interface EnvRow {
	/** `<节点 id>/<规格>` */
	key: string;
	providerId: string;
	provider: string;
	type: string;
	/** 新线程会用的那份 */
	ready?: Snapshot;
	building: boolean;
	prebuild?: Prebuild;
}

const at = (s: Snapshot) => s.readyAt ?? s.createdAt;

/** `rank`：规格在节点里排第几，行按它排（小规格在前）；认不出的排在后面。 */
export function envRows(
	snapshots: readonly Snapshot[],
	prebuilds: readonly Prebuild[],
	rank: (providerId: string, type: string) => number,
): EnvRow[] {
	const rows = new Map<string, EnvRow>();
	const row = (o: Snapshot | Prebuild): EnvRow => {
		const key = `${o.providerId}/${o.type}`;
		let r = rows.get(key);
		if (!r) {
			r = {
				key,
				providerId: o.providerId,
				provider: o.providerName ?? o.providerId,
				type: o.type,
				building: false,
			};
			rows.set(key, r);
		}
		return r;
	};
	for (const s of snapshots) {
		if (s.state === "retired") continue;
		const r = row(s);
		if (s.state === "building") r.building = true;
		else if (!r.ready || at(s) > at(r.ready)) r.ready = s;
	}
	for (const p of prebuilds) {
		const r = row(p);
		r.prebuild = p;
		if (p.state === "building") r.building = true;
	}
	return [...rows.values()].sort(
		(a, b) =>
			a.provider.localeCompare(b.provider) ||
			rank(a.providerId, a.type) - rank(b.providerId, b.type) ||
			a.type.localeCompare(b.type),
	);
}
