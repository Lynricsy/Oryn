/**
 * 开始用之前还缺什么：能跑线程的机器、能对话的模型。只有清单读到了、里面确实一个都没有才算缺；没读到、读失败都不算，
 * 由发送后的结果说明。
 */
import { type QueryClient, useQueryClient } from "@tanstack/react-query";
import { useCallback, useEffect } from "react";
import type { Provider } from "./client";
import {
	chatModels,
	type ModelCatalog,
	modelCatalogKeys,
	modelCatalogQuery,
	useModelCatalog,
} from "./model-catalog-queries";
import { qk, type Runner, useProviders, useRunners } from "./queries";

/** 能新建环境的节点：连上过的才算（连上之前没有 `driver`），此刻离线的也算，消息会等它上线。 */
export function hasOrbProvider(providers: readonly Provider[]): boolean {
	return providers.some(
		(p) => !p.disabledAt && p.driver !== undefined && p.driver !== "runner",
	);
}

/** 连上过的 runner；只建了名字、还没在那台机器上启动的不算。 */
export function hasRunner(runners: readonly Runner[]): boolean {
	return runners.some((r) => r.online || r.lastSeenAt !== undefined);
}

/** 缺机器时隔多久再核对：主人多半正在另一个窗口里执行启动命令。 */
const MACHINE_POLL_MS = 5_000;

function lacksModel(catalog: ModelCatalog | undefined): boolean {
	return (
		catalog !== undefined && !catalog.stale && chatModels(catalog).length === 0
	);
}

/** 还没有接入任何机器（节点与 runner 都没有）；接好后几秒内变为假。 */
export function useNeedsMachine(): boolean {
	const qc = useQueryClient();
	const providers = useProviders().data?.providers;
	const none = providers !== undefined && !hasOrbProvider(providers);
	const runners = useRunners(none).data?.runners;
	const needs = none && runners !== undefined && !hasRunner(runners);
	useEffect(() => {
		if (!needs) return;
		const timer = window.setInterval(() => {
			void qc.invalidateQueries({ queryKey: qk.providers });
			void qc.invalidateQueries({ queryKey: qk.runners });
		}, MACHINE_POLL_MS);
		return () => window.clearInterval(timer);
	}, [needs, qc]);
	return needs;
}

/** 还没有接入任何对话模型。 */
export function useNeedsModel(): boolean {
	return lacksModel(useModelCatalog().data);
}

async function recheck(qc: QueryClient): Promise<boolean> {
	if (!lacksModel(qc.getQueryData<ModelCatalog>(modelCatalogKeys.all)))
		return false;
	// 可能刚在别的标签页或设备上接好；这次没读到就不拦，由发送后的结果说明
	return qc
		.fetchQuery({ ...modelCatalogQuery(), staleTime: 0 })
		.then(lacksModel, () => false);
}

/** 发送前核对有没有模型：`known` 同步看手上的清单，`stillLacks` 在它说没有时重新读一次再下结论。 */
export function useModelGate(): {
	known: () => boolean;
	stillLacks: () => Promise<boolean>;
} {
	const qc = useQueryClient();
	return {
		known: useCallback(
			() => !lacksModel(qc.getQueryData<ModelCatalog>(modelCatalogKeys.all)),
			[qc],
		),
		stillLacks: useCallback(() => recheck(qc), [qc]),
	};
}
