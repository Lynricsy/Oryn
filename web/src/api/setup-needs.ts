/**
 * 开始用之前还缺什么：能跑线程的机器、能对话的模型。只有清单读到了、里面确实一个都没有才算缺；没读到、读失败都不算，
 * 由发送后的结果说明。
 */
import { type QueryClient, useQueryClient } from "@tanstack/react-query";
import { useCallback } from "react";
import type { Provider } from "./client";
import {
	chatModels,
	type ModelCatalog,
	modelCatalogKeys,
	modelCatalogQuery,
	useModelCatalog,
} from "./model-catalog-queries";
import { useProviders, useRunners } from "./queries";

/** 能新建环境的节点（离线的也算：消息会等它上线）。 */
export function hasOrbProvider(providers: readonly Provider[]): boolean {
	return providers.some((p) => !p.disabledAt && p.driver !== "runner");
}

function lacksModel(catalog: ModelCatalog | undefined): boolean {
	return catalog !== undefined && chatModels(catalog).length === 0;
}

/** 还没有接入任何机器（节点与 runner 都没有）。 */
export function useNeedsMachine(): boolean {
	const providers = useProviders().data?.providers;
	const none = providers !== undefined && !hasOrbProvider(providers);
	const runners = useRunners(none).data?.runners;
	return none && runners !== undefined && runners.length === 0;
}

/** 还没有接入任何对话模型。 */
export function useNeedsModel(): boolean {
	return lacksModel(useModelCatalog().data);
}

async function recheck(qc: QueryClient): Promise<boolean> {
	const cached = () => qc.getQueryData<ModelCatalog>(modelCatalogKeys.all);
	if (!lacksModel(cached())) return false;
	// 可能刚在别的标签页或设备上接好
	await qc
		.fetchQuery({ ...modelCatalogQuery(), staleTime: 0 })
		.catch(() => undefined);
	return lacksModel(cached());
}

/**
 * 发送前核对：`known` 同步报告手上的清单里有没有模型，`stillLacks` 在它说没有时重新读一次再下结论。
 */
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
