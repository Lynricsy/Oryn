/** 额度等待的三个操作。都带着眼前这张卡的 `id` 与 `revision`：状态已经变过时控制面回 409，什么也不做。 */
import type { Recovery } from "../lib/recovery";
import { api, type Schemas, unwrap } from "./client";

type Stamp = Pick<Recovery, "id" | "revision">;
const stamp = (r: Recovery): Stamp => ({ id: r.id, revision: r.revision });
const at = (id: string) => ({ params: { path: { id } } });

export async function stopWaiting(
	threadId: string,
	r: Recovery,
): Promise<void> {
	await unwrap(
		api.POST("/api/v1/threads/{id}/recovery/stop", {
			...at(threadId),
			body: stamp(r),
		}),
	);
}

/** 换成这个角色并马上接着做：一次请求办完，同一轮只启动一次。 */
export async function continueAs(
	threadId: string,
	r: Recovery,
	role: string,
): Promise<void> {
	await unwrap(
		api.POST("/api/v1/threads/{id}/recovery/role", {
			...at(threadId),
			body: { ...stamp(r), role },
		}),
	);
}

export async function retryNow(threadId: string, r: Recovery): Promise<void> {
	await unwrap(
		api.POST("/api/v1/threads/{id}/recovery/retry", {
			...at(threadId),
			body: stamp(r),
		}),
	);
}

/** 登录好了，主人点「继续」。返回这一条的实际结果。 */
export async function continueAfterLogin(
	threadId: string,
	r: Recovery,
): Promise<Schemas["LoginRecoveryResult"] | undefined> {
	const results = await unwrap(
		api.POST("/api/v1/recovery/login", {
			body: {
				provider: r.provider,
				action: "continue",
				items: [{ threadId, ...stamp(r) }],
			},
		}),
	);
	return results[0];
}
