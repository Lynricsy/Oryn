/**
 * 房间里会耽搁一会儿的写入（换成员、存白板）：在途与失败按房间记在 mutation 缓存里，侧栏换页、关掉成员层或离开房间再回来
 * 都看得到。同一房间的同一种写入一次只发一个：成员是整份替换的，前一次没落定就再发，会用旧名单把刚移出的加回来。
 */
import {
	useMutation,
	useMutationState,
	useQueryClient,
} from "@tanstack/react-query";
import { usePutRoomBoard, usePutRoomMembers } from "../../api/room-queries";

interface RoomWrite<V, R> {
	pending: boolean;
	/** 最近一次的失败；再发一次或 `reset` 后清掉 */
	error: Error | null;
	/** 最近一次发出的内容 */
	sent: V | undefined;
	/** 前一次还没落定时不发，返回 null */
	run: (value: V) => Promise<R> | null;
	/** 收起失败提示；在途的不受影响 */
	reset: () => void;
}

function useRoomWrite<V, R>(
	kind: "members" | "board",
	roomId: string,
	write: (value: V) => Promise<R>,
): RoomWrite<V, R> {
	const cache = useQueryClient().getMutationCache();
	const mutationKey = ["room-write", kind, roomId];
	const { mutateAsync } = useMutation<R, Error, V>({
		mutationKey,
		mutationFn: write,
		// 没人在看时也留着；每个房间每种只留最近一条
		gcTime: Number.POSITIVE_INFINITY,
	});
	const last = useMutationState({
		filters: { mutationKey },
		select: (m) => m.state,
	}).at(-1);
	const reset = () => {
		for (const m of cache.findAll({ mutationKey }))
			if (m.state.status !== "pending") cache.remove(m);
	};
	return {
		pending: last?.status === "pending",
		error: (last?.error as Error | null | undefined) ?? null,
		sent: last?.variables as V | undefined,
		run: (value) => {
			if (cache.find({ mutationKey, status: "pending" })) return null;
			reset();
			return mutateAsync(value);
		},
		reset,
	};
}

interface MembersChange {
	botIds: string[];
	/** 只是移出这一个；「调整成员」不给 */
	removing?: string;
}

export function useRoomMembersWrite(roomId: string) {
	const { mutateAsync } = usePutRoomMembers(roomId);
	return useRoomWrite("members", roomId, (v: MembersChange) =>
		mutateAsync(v.botIds),
	);
}

export function useRoomBoardWrite(roomId: string) {
	return useRoomWrite("board", roomId, usePutRoomBoard(roomId).mutateAsync);
}
