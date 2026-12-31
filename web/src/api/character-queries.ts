/**
 * 角色库：自己做的角色（自带的 6 个写在 `components/character/builtin.ts`，不经过这里）。
 *
 * 换版、删除、恢复会让用着它的 Bot 的身份变，`assistant.identity.changed` 到了就让这里一起失效
 * （`useRealtimeAssistantIdentitySync`）；存进新的一版、制作有进展时推 `characters.changed`。
 */
import {
	type QueryClient,
	useMutation,
	useQuery,
	useQueryClient,
} from "@tanstack/react-query";
import { useEffect } from "react";
import type { LayeredPack } from "../components/character/layered/format";
import { type RealtimeClient, realtime } from "../realtime/socket";
import { api, type Schemas, unwrap } from "./client";
import {
	faceOf,
	fetchBotIdentity,
	identityBody,
	identityKeys,
	saveBotIdentity,
} from "./identity-queries";
import { invalidateRealtime } from "./realtime-sync";

export type CharacterInfo = Schemas["CharacterInfo"];
export type CharacterJob = Schemas["CharacterJob"];

export const characterKeys = {
	all: identityKeys.characters,
	list: (deleted: boolean) => ["characters", "list", deleted] as const,
	one: (id: string) => ["characters", "one", id] as const,
	made: (id: string, version: number) =>
		["characters", "made", id, version] as const,
	versions: (id: string) => ["characters", "versions", id] as const,
	jobs: ["character-jobs"] as const,
	job: (id: string) => ["character-jobs", id] as const,
};

export function useCharacters(deleted: boolean) {
	return useQuery({
		queryKey: characterKeys.list(deleted),
		staleTime: 30_000,
		queryFn: async () =>
			(
				await unwrap(
					api.GET("/api/v1/characters", {
						params: { query: deleted ? { deleted: true } : {} },
					}),
				)
			).characters,
	});
}

/** 一个角色现在用的角色包。同一个角色在几处出现时共用一份，图片也只取一次。 */
export function useCharacterPack(id: string, enabled = true) {
	return useQuery({
		queryKey: characterKeys.one(id),
		enabled,
		staleTime: Number.POSITIVE_INFINITY,
		queryFn: async () =>
			// 存的时候由服务端逐项检查过
			(
				await unwrap(
					api.GET("/api/v1/characters/{id}", { params: { path: { id } } }),
				)
			).pack as unknown as LayeredPack,
	});
}

export function useCharacterVersions(id: string) {
	return useQuery({
		queryKey: characterKeys.versions(id),
		queryFn: async () =>
			(
				await unwrap(
					api.GET("/api/v1/characters/{id}/versions", {
						params: { path: { id } },
					}),
				)
			).versions,
	});
}

/** 角色的某一版：它的角色包，和角色此刻的情况（现在用哪一版、删了没有）。 */
export function useMadeCharacter(
	id: string | undefined,
	version: number | undefined,
) {
	return useQuery({
		queryKey: characterKeys.made(id ?? "", version ?? 0),
		enabled: id !== undefined && version !== undefined,
		queryFn: async () => {
			const { character, pack } = await unwrap(
				api.GET("/api/v1/characters/{id}", {
					params: { path: { id: id ?? "" }, query: { version } },
				}),
			);
			return { character, pack: pack as unknown as LayeredPack };
		},
	});
}

/** 一次制作走到哪了。 */
export function useCharacterJob(id: string) {
	return useQuery({
		queryKey: characterKeys.job(id),
		queryFn: () =>
			unwrap(
				api.GET("/api/v1/character-jobs/{jobId}", {
					params: { path: { jobId: id } },
				}),
			),
	});
}

export function useCancelCharacterJob() {
	const qc = useQueryClient();
	return useMutation({
		mutationFn: (id: string) =>
			unwrap(
				api.POST("/api/v1/character-jobs/{jobId}/cancel", {
					params: { path: { jobId: id } },
				}),
			),
		onSettled: (_job, _error, id) =>
			qc.invalidateQueries({ queryKey: characterKeys.job(id) }),
	});
}

/** 制作有进展时重取那一次活；角色库变了、（重新）连上时全部重取。 */
export function useRealtimeCharactersSync(
	client: Pick<RealtimeClient, "onCharactersChanged"> = realtime,
): void {
	const qc = useQueryClient();
	useEffect(
		() =>
			client.onCharactersChanged((jobId) => {
				if (jobId) {
					invalidateRealtime(qc, client, {
						queryKey: characterKeys.job(jobId),
					});
					return;
				}
				invalidateRealtime(qc, client, { queryKey: characterKeys.jobs });
				invalidateRealtime(qc, client, { queryKey: characterKeys.all });
			}),
		[client, qc],
	);
}

/** 换版、删除、恢复之后：角色和用着它的 Bot 都重取。 */
const refresh = (qc: QueryClient) =>
	Promise.all([
		qc.invalidateQueries({ queryKey: characterKeys.all }),
		qc.invalidateQueries({ queryKey: ["bots"] }),
		qc.invalidateQueries({ queryKey: identityKeys.assistant }),
	]);

const switchVersion = (id: string, version: number) =>
	unwrap(
		api.POST("/api/v1/characters/{id}/versions/{version}/use", {
			params: { path: { id, version } },
		}),
	);

export function useUseCharacterVersion() {
	const qc = useQueryClient();
	return useMutation({
		mutationFn: ({ id, version }: { id: string; version: number }) =>
			switchVersion(id, version),
		onSuccess: () => refresh(qc),
	});
}

/**
 * 给一个 Bot 换上角色的某一版。结果是撤销：头像和版本都换回去；之后已经另选了头像的不动它。
 */
export function useWearCharacter(botId: string) {
	const qc = useQueryClient();
	return useMutation({
		mutationFn: async ({
			character: { id, version: before },
			version,
		}: {
			character: CharacterInfo;
			version: number;
		}) => {
			const old = await fetchBotIdentity(botId);
			if (before !== version) await switchVersion(id, version);
			if (faceOf(old) !== id)
				await saveBotIdentity(
					qc,
					botId,
					identityBody(old, { avatar: { avatarCharacter: id } }),
				);
			return async () => {
				const now = await fetchBotIdentity(botId);
				if (faceOf(old) !== id && faceOf(now) === id)
					await saveBotIdentity(qc, botId, identityBody(now, { avatar: old }));
				if (before !== version) await switchVersion(id, before);
				await refresh(qc);
			};
		},
		onSettled: () => refresh(qc),
	});
}

/** 导入一个现成的角色包（zip）。不合格时抛 `ApiError`，`bad_character` 的 `message` 写明哪里不对。 */
export function useImportCharacter() {
	const qc = useQueryClient();
	return useMutation({
		mutationFn: (file: Blob) =>
			unwrap(
				api.POST("/api/v1/characters/import", {
					headers: { "Content-Type": "application/octet-stream" },
					// Blob 原样发出
					body: file as unknown as string,
					bodySerializer: (b) => b as unknown as Blob,
				}),
			),
		onSuccess: () => refresh(qc),
	});
}

export function useDeleteCharacter() {
	const qc = useQueryClient();
	return useMutation({
		mutationFn: (id: string) =>
			unwrap(
				api.DELETE("/api/v1/characters/{id}", { params: { path: { id } } }),
			),
		onSuccess: () => refresh(qc),
	});
}

export function useRestoreCharacter() {
	const qc = useQueryClient();
	return useMutation({
		mutationFn: (id: string) =>
			unwrap(
				api.POST("/api/v1/characters/{id}/restore", {
					params: { path: { id } },
				}),
			),
		onSuccess: () => refresh(qc),
	});
}
