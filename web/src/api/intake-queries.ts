/**
 * 分享进来的落点（M52 计划 2.2，`GET intake/targets`）：选择页、壳的直达目标（Android 分享快捷方式）都读这一份，
 * 排序只在服务端一处。没有专门的推送：选择页打开时、启动后与回到前台时各取一次（`useIntakeTargetsSync` 顺带同步给壳）。
 */
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { useEffect } from "react";
import { host } from "../lib/host";
import { api, type Schemas, unwrap } from "./client";

export type IntakeTargets = Schemas["IntakeTargets"];
export type IntakeTarget = Schemas["IntakeTarget"];

export const intakeKeys = {
	targets: ["intake", "targets"] as const,
};

function fetchIntakeTargets(): Promise<IntakeTargets> {
	return unwrap(api.GET("/api/v1/intake/targets"));
}

/** 选择页用：每次打开都重新取（落点随最近发话变），取到前先显示缓存。 */
export function useIntakeTargets(enabled: boolean) {
	return useQuery({
		queryKey: intakeKeys.targets,
		queryFn: fetchIntakeTargets,
		enabled,
		staleTime: 0,
		refetchOnMount: "always",
	});
}

/**
 * 启动后（鉴权通过）与回到前台时取一次落点，交给壳（`host.intake.setTargets`）；壳不支持（浏览器、旧壳）时不取，
 * 桌面壳也不取（它没有直达分享目标，`host_intake_targets_set` 是空操作）。
 * 取失败不提示：下次回到前台再试，壳里沿用上一份。
 */
export function useIntakeTargetsSync(authed: boolean): void {
	const qc = useQueryClient();
	useEffect(() => {
		const intake = host.intake;
		if (!authed || !intake || !host.mobile) return;
		const sync = () => {
			if (!host.isForeground()) return;
			void qc
				.fetchQuery({
					queryKey: intakeKeys.targets,
					queryFn: fetchIntakeTargets,
					staleTime: 0,
				})
				.then(
					(r) => intake.setTargets(r.targets),
					() => undefined,
				);
		};
		sync();
		return host.onForegroundChange(sync);
	}, [authed, qc]);
}
