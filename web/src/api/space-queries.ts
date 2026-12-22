/**
 * Space 与全局助手的 REST（M9）。Space 的线程不另行请求：从线程索引里按 `spaceId` 过滤（实时）。
 * Space 本身没有实时推送：增删改成功后让 `spaceKeys.all` 失效。笔记例外：协调者随时会改写，经 WS `space_notes.changed` 推送。
 */
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useEffect } from "react";
import { realtime } from "../realtime/socket";
import { indexStore } from "../state/stores";
import { ApiError, api, type Schemas, type Thread, unwrap } from "./client";
import { invalidateRealtime } from "./realtime-sync";

export type Space = Schemas["Space"];
export type SpaceNotes = Schemas["SpaceNotes"];
/** 每份笔记的字数上限（同服务端 `maxSpaceNotes`）。 */
export const SPACE_NOTES_LIMIT = 4000;
export type SpaceProgressDay = Schemas["SpaceProgressDay"];

export const spaceKeys = {
	all: ["spaces"] as const,
	list: (archived: boolean) => ["spaces", "list", { archived }] as const,
	one: (id: string) => ["spaces", "one", id] as const,
	notes: (id: string) => ["spaces", "notes", id] as const,
	progress: (id: string, days: number, tz: string) =>
		["spaces", "progress", id, { days, tz }] as const,
};

/** 浏览器时区（进度图的自然日边界）。 */
export function browserTimeZone(): string {
	try {
		return Intl.DateTimeFormat().resolvedOptions().timeZone || "UTC";
	} catch {
		return "UTC";
	}
}

export function useSpaces(archived = false) {
	return useQuery({
		queryKey: spaceKeys.list(archived),
		queryFn: () =>
			unwrap(
				api.GET("/api/v1/spaces", {
					params: { query: archived ? { archived: true } : {} },
				}),
			),
		staleTime: 15_000,
	});
}

export function useSpace(id: string) {
	const qc = useQueryClient();
	return useQuery({
		queryKey: spaceKeys.one(id),
		enabled: Boolean(id),
		staleTime: 30_000,
		initialData: () => {
			if (!id) return undefined;
			const active = qc.getQueryData<{ spaces: Space[] }>(
				spaceKeys.list(false),
			);
			const found = active?.spaces.find((s) => s.id === id);
			if (found) return found;
			const archived = qc.getQueryData<{ spaces: Space[] }>(
				spaceKeys.list(true),
			);
			return archived?.spaces.find((s) => s.id === id);
		},
		initialDataUpdatedAt: () =>
			qc.getQueryState(spaceKeys.list(false))?.dataUpdatedAt ??
			qc.getQueryState(spaceKeys.list(true))?.dataUpdatedAt,
		queryFn: () =>
			unwrap(api.GET("/api/v1/spaces/{id}", { params: { path: { id } } })),
	});
}

/** 近 `days` 天的进度；索引里本 Space 的线程变化（归档、交付、新建）时由页面失效重取。 */
export function useSpaceProgress(id: string, days = 30) {
	const tz = browserTimeZone();
	return useQuery({
		queryKey: spaceKeys.progress(id, days, tz),
		enabled: Boolean(id),
		staleTime: 30_000,
		queryFn: () =>
			unwrap(
				api.GET("/api/v1/spaces/{id}/progress", {
					params: { path: { id }, query: { days, tz } },
				}),
			),
	});
}

/** Space 的两份笔记；挂载期间随 `space_notes.changed` 重取。 */
export function useSpaceNotes(id: string) {
	const qc = useQueryClient();
	useEffect(
		() =>
			realtime.onSpaceNotesChanged((spaceId) => {
				if (spaceId === null || spaceId === id)
					invalidateRealtime(qc, realtime, { queryKey: spaceKeys.notes(id) });
			}),
		[qc, id],
	);
	return useQuery({
		queryKey: spaceKeys.notes(id),
		enabled: Boolean(id),
		queryFn: () =>
			unwrap(
				api.GET("/api/v1/spaces/{id}/notes", { params: { path: { id } } }),
			),
	});
}

/** 写笔记时修订号不符（409）：读到之后又被改过。 */
export const isNotesConflict = (error: unknown) =>
	error instanceof ApiError && error.code === "conflict";

/** 写笔记：成功后写回缓存；修订号不符（409 `conflict`）时重取，让界面拿到最新的那一版。 */
function useNotesMutation<T>(
	id: string,
	mutationFn: (input: T) => Promise<SpaceNotes>,
) {
	const qc = useQueryClient();
	return useMutation({
		mutationFn,
		onSuccess: (saved) => qc.setQueryData(spaceKeys.notes(id), saved),
		onError: (error) => {
			if (isNotesConflict(error))
				void qc.invalidateQueries({ queryKey: spaceKeys.notes(id) });
		},
	});
}

/** 整体改写主人的笔记。 */
export function usePutSpaceOwnerNotes(id: string) {
	return useNotesMutation(id, (body: Schemas["SpaceOwnerNotesInput"]) =>
		unwrap(
			api.PUT("/api/v1/spaces/{id}/notes/owner", {
				params: { path: { id } },
				body,
			}),
		),
	);
}

/** 清空协调者的笔记；参数是正在显示的 `notesRevision`。 */
export function useClearSpaceAgentNotes(id: string) {
	return useNotesMutation(id, (baseRevision: number) =>
		unwrap(
			api.DELETE("/api/v1/spaces/{id}/notes/coordinator", {
				params: { path: { id }, query: { baseRevision } },
			}),
		),
	);
}

function useInvalidateSpaces() {
	const qc = useQueryClient();
	return () => qc.invalidateQueries({ queryKey: spaceKeys.all });
}

export function useCreateSpace() {
	const invalidate = useInvalidateSpaces();
	return useMutation({
		mutationFn: (body: Schemas["SpaceCreate"]) =>
			unwrap(api.POST("/api/v1/spaces", { body })),
		onSuccess: () => invalidate(),
	});
}

export function useUpdateSpace(id: string) {
	const invalidate = useInvalidateSpaces();
	return useMutation({
		mutationFn: (body: Schemas["SpacePatch"]) =>
			unwrap(
				api.PATCH("/api/v1/spaces/{id}", { params: { path: { id } }, body }),
			),
		onSuccess: () => invalidate(),
	});
}

export function useDeleteSpace() {
	const invalidate = useInvalidateSpaces();
	return useMutation({
		mutationFn: (id: string) =>
			unwrap(api.DELETE("/api/v1/spaces/{id}", { params: { path: { id } } })),
		onSuccess: () => invalidate(),
	});
}

/**
 * 新建一个全局助手对话并写入索引（不等推送，页面随即跳过去）。给了 `body`（首屏发送，M13）时，
 * 新对话以其中的提示词、库文件与图片作为第一条用户消息，并用所选模型与思考档位；`botId` 指定它属于哪个 Bot（M44，缺省主 Bot）。
 */
export async function createAssistantConversation(
	body?: Schemas["CreateAssistantConversationRequest"],
): Promise<Thread> {
	const res = await unwrap(
		api.POST("/api/v1/assistant/conversations", body ? { body } : {}),
	);
	indexStore.getState().upsertThread(res.thread);
	return res.thread;
}
