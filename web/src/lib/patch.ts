/**
 * 设置的部分修改：只提交改过的字段。页面显示的旧值（另一台设备刚改过、断线期间没跟上）不能跟着写回去。
 * - 有 PATCH 接口的直接发 `Patch`；
 * - 只有整体替换接口的，由查询层在提交前取最新值、`mergePatch` 之后再 PUT；
 * - 一个字段本身是整个替换的列表或表时，传函数，在服务端最新值上增删。
 */

/** 没出现的字段不动，null = 清除。 */
export type Patch<T> = { [K in keyof T]?: T[K] | null };

export type Edit<S, P = Patch<S>> = P | ((latest: S) => P);

/** 要提交的部分修改；传的是函数时先用 `load` 取最新值。 */
export async function resolveEdit<S, P extends object>(
	edit: Edit<S, P>,
	load: () => Promise<S>,
): Promise<P> {
	return typeof edit === "function" ? edit(await load()) : edit;
}

/** 把部分修改盖到 `saved` 上（同服务端 PATCH：字段整个替换）。 */
export function mergePatch<T extends object>(saved: T, patch: Patch<T>): T {
	const next = { ...saved };
	for (const k in patch) {
		const v = patch[k];
		if (v === null) delete next[k];
		else if (v !== undefined) next[k] = v as T[typeof k];
	}
	return next;
}

/** 请求在途时先显示要改成的值；`edit` 为 undefined 时就是 `saved`。 */
export function withEdit<S extends object>(
	saved: S,
	edit: Edit<S> | undefined,
): S {
	if (edit === undefined) return saved;
	return mergePatch(saved, typeof edit === "function" ? edit(saved) : edit);
}

/** `next` 里与打开表单时（`opened`）不同的字段。 */
export function changedOnly<T extends object>(next: T, opened: T): Partial<T> {
	const out: Partial<T> = {};
	for (const k in next)
		if (JSON.stringify(next[k]) !== JSON.stringify(opened[k])) out[k] = next[k];
	return out;
}
