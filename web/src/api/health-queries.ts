/**
 * 健康数据（M57）：服务端的同意与同步状态 `GET / PUT /api/v1/settings/health`，以及 iPhone 壳里的本机开关。
 * 同意与本机开关是两件事：同意决定 Bot 能不能用、服务器收不收；本机开关决定这台 iPhone 读不读「健康」。
 */
import {
	type QueryClient,
	type UseQueryResult,
	useQuery,
} from "@tanstack/react-query";
import { type HealthHostState, host } from "../lib/host";
import { api, type Schemas, unwrap } from "./client";

export type HealthSettings = Schemas["HealthSettings"];

export const healthSettingsKey = ["settings", "health"] as const;
const healthDeviceKey = ["host", "health"] as const;

export function useHealthSettings(): UseQueryResult<HealthSettings> {
	return useQuery({
		queryKey: healthSettingsKey,
		queryFn: () => unwrap(api.GET("/api/v1/settings/health")),
		refetchOnWindowFocus: true,
	});
}

/** 这台设备的状态；不是带健康数据能力的 iPhone 壳时为 null。 */
export function useHealthDevice(): UseQueryResult<HealthHostState | null> {
	return useQuery({
		queryKey: healthDeviceKey,
		queryFn: async () => (await host.mobile?.health?.state()) ?? null,
		refetchOnWindowFocus: true,
	});
}

/** 同意或撤回；撤回时服务器删除全部健康数据，这台 iPhone 也停止读取。 */
export async function setHealthConsent(
	qc: QueryClient,
	enabled: boolean,
): Promise<void> {
	await qc.cancelQueries({ queryKey: healthSettingsKey });
	const saved = await unwrap(
		api.PUT("/api/v1/settings/health", { body: { enabled } }),
	);
	qc.setQueryData(healthSettingsKey, saved);
	if (!enabled) {
		await host.mobile?.health?.disable();
		await qc.invalidateQueries({ queryKey: healthDeviceKey });
	}
}

/** 在这台 iPhone 上开启（弹系统授权页）或立即同步；不论成败都重取两边的状态。 */
export async function syncHealthDevice(
	qc: QueryClient,
	action: "enable" | "sync",
): Promise<void> {
	try {
		await host.mobile?.health?.[action]();
	} finally {
		await Promise.all([
			qc.invalidateQueries({ queryKey: healthSettingsKey }),
			qc.invalidateQueries({ queryKey: healthDeviceKey }),
		]);
	}
}
