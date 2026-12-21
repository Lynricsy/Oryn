import { api, type Schemas, unwrap } from "../api/client";
import type { operations } from "../api/schema";

export type OrbProcessOwner = Schemas["OrbProcessOwner"];
export type OrbProcess = Schemas["OrbProcess"];
export type OrbProcTop = Schemas["OrbProcTop"];
export type OrbProcTopQuery = NonNullable<
	operations["getOrbProcTop"]["parameters"]["query"]
>;

/** 按需采样一次工作区进程，不唤醒停机的 orb。 */
export function getOrbProcTop(
	id: string,
	query?: OrbProcTopQuery,
	signal?: AbortSignal,
): Promise<OrbProcTop> {
	return unwrap(
		api.GET("/api/v1/orbs/{id}/proc/top", {
			params: { path: { id }, query },
			signal,
		}),
	);
}
