/**
 * 输入框的常用语与习惯（M47）：设置、常用语的增删改与重排、按线程的候选、展示登记与接受反馈、清空学习记录。
 * - 都是账号级数据，查询键都在 `["composer"]` 下；收到 WS `composer.changed`（常用语、设置变了或习惯被清空）与每次
 *   （重新）连上时整体失效（`useRealtimeComposerSync`，在应用壳里调用一次）。
 * - 写操作成功后直接写回缓存并让候选失效（WS 推送之外的兜底，多端各自经推送对账）。
 * - 习惯随主人发消息在控制面增量学习、不推送：输入区在回合结束时自行让本线程的候选失效。
 * - `shown` / `feedback` 是尽力上报：失败不打扰主人（只影响习惯的排序）。
 */
import {
	type QueryClient,
	useMutation,
	useQuery,
	useQueryClient,
} from "@tanstack/react-query";
import { useEffect } from "react";
import { mergePatch, type Patch } from "../lib/patch";
import { type RealtimeClient, realtime } from "../realtime/socket";
import { api, type Schemas, unwrap } from "./client";
import { invalidateRealtime } from "./realtime-sync";

export type ComposerSettings = Schemas["ComposerSettings"];
export type ComposerPhrase = Schemas["ComposerPhrase"];
export type ComposerSuggestions = Schemas["ComposerSuggestions"];

/** 常用语条数与每条长度上限（同服务端）。 */
export const MAX_PHRASES = 50;
export const MAX_PHRASE_CHARS = 120;

const SETTINGS_STALE_MS = 5 * 60_000;
const SUGGESTIONS_STALE_MS = 60_000;

/** 缺省设置（服务端尚未初始化所有者时也是都开）。 */
export const DEFAULT_COMPOSER_SETTINGS: ComposerSettings = {
	learning: true,
	phrases: true,
};

export const composerKeys = {
	/** 前缀：全部失效 */
	all: ["composer"] as const,
	settings: ["composer", "settings"] as const,
	phrases: ["composer", "phrases"] as const,
	/** 前缀：全部线程的候选 */
	suggestionsAll: ["composer", "suggestions"] as const,
	/** `threadId` 省略 = 首页新建输入框（只有常用语） */
	suggestions: (threadId?: string) =>
		["composer", "suggestions", threadId ?? ""] as const,
};

export function useComposerSettings() {
	return useQuery({
		queryKey: composerKeys.settings,
		staleTime: SETTINGS_STALE_MS,
		queryFn: () => unwrap(api.GET("/api/v1/composer/settings")),
	});
}

/** 改设置里的一项：接口整体替换，提交前先取最新值合并；乐观写入，失败回滚。 */
export function usePutComposerSettings() {
	const qc = useQueryClient();
	return useMutation({
		mutationFn: async (patch: Patch<ComposerSettings>) => {
			const latest = await unwrap(api.GET("/api/v1/composer/settings"));
			return unwrap(
				api.PUT("/api/v1/composer/settings", {
					body: mergePatch(latest, patch),
				}),
			);
		},
		onMutate: (patch) => {
			const prev = qc.getQueryData<ComposerSettings>(composerKeys.settings);
			if (prev) qc.setQueryData(composerKeys.settings, mergePatch(prev, patch));
			return { prev };
		},
		onError: (_e, _next, ctx) => {
			if (ctx?.prev) qc.setQueryData(composerKeys.settings, ctx.prev);
		},
		onSuccess: (saved) => {
			qc.setQueryData(composerKeys.settings, saved);
			void qc.invalidateQueries({ queryKey: composerKeys.suggestionsAll });
		},
	});
}

export function useComposerPhrases() {
	return useQuery({
		queryKey: composerKeys.phrases,
		staleTime: SETTINGS_STALE_MS,
		queryFn: async () =>
			(await unwrap(api.GET("/api/v1/composer/phrases"))).phrases,
	});
}

function phrasesChanged(qc: QueryClient, phrases?: ComposerPhrase[]): void {
	if (phrases) qc.setQueryData(composerKeys.phrases, phrases);
	else void qc.invalidateQueries({ queryKey: composerKeys.phrases });
	void qc.invalidateQueries({ queryKey: composerKeys.suggestionsAll });
}

/** 新增（排在最后）或改写一条常用语；`id` 省略 = 新增。 */
export function useSaveComposerPhrase() {
	const qc = useQueryClient();
	return useMutation({
		mutationFn: ({ id, text }: { id?: string; text: string }) =>
			id === undefined
				? unwrap(api.POST("/api/v1/composer/phrases", { body: { text } }))
				: unwrap(
						api.PATCH("/api/v1/composer/phrases/{id}", {
							params: { path: { id } },
							body: { text },
						}),
					),
		onSuccess: (saved) => {
			const cur = qc.getQueryData<ComposerPhrase[]>(composerKeys.phrases);
			phrasesChanged(
				qc,
				cur &&
					(cur.some((p) => p.id === saved.id)
						? cur.map((p) => (p.id === saved.id ? saved : p))
						: [...cur, saved]),
			);
		},
	});
}

export function useDeleteComposerPhrase() {
	const qc = useQueryClient();
	return useMutation({
		mutationFn: (id: string) =>
			unwrap(
				api.DELETE("/api/v1/composer/phrases/{id}", {
					params: { path: { id } },
				}),
			),
		onSuccess: (_r, id) => {
			const cur = qc.getQueryData<ComposerPhrase[]>(composerKeys.phrases);
			phrasesChanged(
				qc,
				cur?.filter((p) => p.id !== id),
			);
		},
	});
}

/** 整体重排（`ids` 是全部常用语的新顺序）；乐观写入，失败回滚。 */
export function useReorderComposerPhrases() {
	const qc = useQueryClient();
	return useMutation({
		mutationFn: async (ids: string[]) =>
			(
				await unwrap(
					api.PUT("/api/v1/composer/phrases/order", { body: { ids } }),
				)
			).phrases,
		onMutate: (ids) => {
			const prev = qc.getQueryData<ComposerPhrase[]>(composerKeys.phrases);
			if (prev) {
				const byId = new Map(prev.map((p) => [p.id, p]));
				qc.setQueryData(
					composerKeys.phrases,
					ids.flatMap((id) => byId.get(id) ?? []),
				);
			}
			return { prev };
		},
		onError: (_e, _ids, ctx) => {
			if (ctx?.prev) qc.setQueryData(composerKeys.phrases, ctx.prev);
		},
		onSuccess: (phrases) => phrasesChanged(qc, phrases),
	});
}

/** 清空全部学习记录（习惯与待结算的展示）。 */
export function useClearComposerHabits() {
	const qc = useQueryClient();
	return useMutation({
		mutationFn: () => unwrap(api.DELETE("/api/v1/composer/habits")),
		onSuccess: () =>
			void qc.invalidateQueries({ queryKey: composerKeys.suggestionsAll }),
	});
}

/** 输入框候选：给 `threadId` 时含这个线程分组的习惯，不给（首页）只有常用语。 */
export function useComposerSuggestions(threadId?: string, enabled = true) {
	return useQuery({
		queryKey: composerKeys.suggestions(threadId),
		enabled,
		staleTime: SUGGESTIONS_STALE_MS,
		queryFn: () =>
			unwrap(
				api.GET("/api/v1/composer/suggestions", {
					params: { query: threadId ? { threadId } : {} },
				}),
			),
	});
}

/** 登记一次展示（尽力而为）。 */
export function markComposerShown(threadId: string, shown: string[]): void {
	void unwrap(
		api.POST("/api/v1/composer/shown", { body: { threadId, shown } }),
	).catch(() => undefined);
}

/** 主人接受了一个候选（Tab / 点击，尽力而为）。 */
export function postComposerFeedback(
	threadId: string,
	accepted: string,
	shown: string[],
): void {
	void unwrap(
		api.POST("/api/v1/composer/feedback", {
			body: { threadId, accepted, shown },
		}),
	).catch(() => undefined);
}

/** 常用语与习惯和服务端对账：收到 `composer.changed`、或 WS（重新）连上时全部失效。在应用壳里调用一次。 */
export function useRealtimeComposerSync(
	client: Pick<RealtimeClient, "onComposerChanged"> = realtime,
): void {
	const qc = useQueryClient();
	useEffect(
		() =>
			client.onComposerChanged(() => {
				invalidateRealtime(qc, client, { queryKey: composerKeys.all });
			}),
		[client, qc],
	);
}
