/**
 * 角色库：自己做的角色（自带的 6 个写在 `components/character/builtin.ts`，不经过这里）。
 *
 * 没有专门的推送：换版、删除、恢复会让用着它的 Bot 的身份变，`assistant.identity.changed` 到了就让这里一起失效
 * （`useRealtimeAssistantIdentitySync`）。
 */
import {
	type QueryClient,
	useMutation,
	useQuery,
	useQueryClient,
} from "@tanstack/react-query";
import type { LayeredPack } from "../components/character/layered/format";
import { api, type Schemas, unwrap } from "./client";
import { identityKeys } from "./identity-queries";

export type CharacterInfo = Schemas["CharacterInfo"];

export const characterKeys = {
	all: identityKeys.characters,
	list: (deleted: boolean) => ["characters", "list", deleted] as const,
	one: (id: string) => ["characters", "one", id] as const,
	versions: (id: string) => ["characters", "versions", id] as const,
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

/** 换版、删除、恢复之后：角色和用着它的 Bot 都重取。 */
const refresh = (qc: QueryClient) =>
	Promise.all([
		qc.invalidateQueries({ queryKey: characterKeys.all }),
		qc.invalidateQueries({ queryKey: ["bots"] }),
		qc.invalidateQueries({ queryKey: identityKeys.assistant }),
	]);

export function useUseCharacterVersion() {
	const qc = useQueryClient();
	return useMutation({
		mutationFn: ({ id, version }: { id: string; version: number }) =>
			unwrap(
				api.POST("/api/v1/characters/{id}/versions/{version}/use", {
					params: { path: { id, version } },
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
