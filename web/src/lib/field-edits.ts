/**
 * 要手动保存的表单与服务端值的合并：只记主人改过的字段，和开始改时那个字段的服务端值。
 * - 没动过的字段始终显示服务端的最新值，别处保存、断线重连后的重取都会跟上；
 * - 改过的字段留着主人写的，不被别处的更新覆盖；
 * - 同一字段别处也改了、且两边不同，算冲突（{@link FieldEdits.conflicts}）：由主人选用哪一份，选之前不能保存。
 * 保存时只发改过的字段，免得把没动过的旧值写回去。提示见 `components/settings/FieldConflicts.tsx`。
 */
import { useRef, useState } from "react";

export interface FieldEdit<V> {
	value: V;
	/** 开始改时（或上次选了「保留我写的」、保存成功时）的服务端值 */
	base: V;
}

export type Edits<T> = { readonly [K in keyof T]?: FieldEdit<T[K]> };

/** 清空的字段可能是 undefined、null 或空串，都当作没填。 */
function same(a: unknown, b: unknown): boolean {
	return a === b || JSON.stringify(a || null) === JSON.stringify(b || null);
}

export function mergeEdits<T extends object>(server: T, edits: Edits<T>): T {
	const next = { ...server };
	for (const k in edits) {
		const e = edits[k];
		if (e) next[k] = e.value;
	}
	return next;
}

/** 与服务端值不同、需要保存的字段。 */
export function changedFields<T extends object>(
	server: T,
	edits: Edits<T>,
): (keyof T)[] {
	const keys: (keyof T)[] = [];
	for (const k in edits) {
		const e = edits[k];
		if (e && !same(e.value, server[k])) keys.push(k);
	}
	return keys;
}

/** 两边都改了、改得不一样的字段。 */
export function conflictingFields<T extends object>(
	server: T,
	edits: Edits<T>,
): (keyof T)[] {
	return changedFields(server, edits).filter(
		(k) => !same(edits[k]?.base, server[k]),
	);
}

/** 联动的字段（如 provider 与它的规格）一起算改过：别处只改了其中一个也要让主人看到。 */
type Groups<T> = readonly (readonly (keyof T)[])[];

export interface FieldEdits<T> {
	/** 表单要显示的值 */
	value: T;
	/** 合并时用的服务端值 */
	server: T;
	edits: Edits<T>;
	dirty: boolean;
	conflicts: readonly (keyof T)[];
	set: <K extends keyof T>(k: K, v: T[K]) => void;
	/** 冲突时用别处的值 */
	takeTheirs: (k: keyof T) => void;
	/** 冲突时保留主人写的，保存时盖掉别处的值 */
	keepMine: (k: keyof T) => void;
	/** 放弃全部改动 */
	reset: () => void;
	/** 拿到比参数里新的服务端值（保存的应答、保存前重取到的）：先用它，等参数跟上 */
	adopt: (server: T) => void;
	/** `sent` 已保存成 `saved`：保存途中又改过的字段留着，其余交还给服务端值 */
	settle: (sent: Edits<T>, saved: T) => void;
}

export function useFieldEdits<T extends object>(
	server: T,
	groups: Groups<T> = [],
): FieldEdits<T> {
	const [edits, setEdits] = useState<Edits<T>>({});
	const [newer, setNewer] = useState<{ server: T; over: string } | null>(null);
	const key = JSON.stringify(server);
	const latestKey = useRef(key);
	latestKey.current = key;
	// 参数变了就是查询重取到了新值
	if (newer && newer.over !== key) setNewer(null);
	const current = newer?.over === key ? newer.server : server;
	// 写的内容都与服务端一致了（别处改成了同样的）：忘掉改动，之后照常跟着服务端值走
	const dirty = changedFields(current, edits).length > 0;
	if (!dirty && Object.keys(edits).length > 0) setEdits({});
	const groupOf = (k: keyof T) => groups.find((g) => g.includes(k)) ?? [k];
	const without = (all: Edits<T>, keys: readonly (keyof T)[]) => {
		const next = { ...all };
		for (const k of keys) delete next[k];
		return next;
	};
	const adopt = (next: T) =>
		setNewer({ server: next, over: latestKey.current });
	return {
		value: mergeEdits(current, edits),
		server: current,
		edits,
		dirty,
		conflicts: conflictingFields(current, edits),
		set: (k, v) =>
			setEdits((prev) => {
				const keys = groupOf(k);
				const next: { [F in keyof T]?: FieldEdit<T[F]> } = { ...prev };
				for (const m of keys)
					next[m] ??= { value: current[m], base: current[m] };
				const edit = next[k];
				next[k] = { value: v, base: edit ? edit.base : current[k] };
				// 改回原样 = 没改过，之后照常跟着服务端值走
				return keys.every((m) => same(next[m]?.value, next[m]?.base))
					? without(next, keys)
					: next;
			}),
		takeTheirs: (k) => setEdits((prev) => without(prev, groupOf(k))),
		keepMine: (k) =>
			setEdits((prev) => {
				const next: { [F in keyof T]?: FieldEdit<T[F]> } = { ...prev };
				for (const m of groupOf(k)) {
					const e = next[m];
					if (e) next[m] = { value: e.value, base: current[m] };
				}
				return next;
			}),
		reset: () => setEdits({}),
		adopt,
		settle: (sent, saved) => {
			adopt(saved);
			setEdits((prev) => {
				const next: { [F in keyof T]?: FieldEdit<T[F]> } = { ...prev };
				for (const k in sent) {
					const e = next[k];
					if (!e) continue;
					if (same(e.value, sent[k]?.value)) delete next[k];
					else next[k] = { value: e.value, base: saved[k] };
				}
				return next;
			});
		},
	};
}
