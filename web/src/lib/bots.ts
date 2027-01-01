/**
 * 多 Bot（M44）的路由与归属：主 Bot 的 id、助手对话属于哪个 Bot、当前路由下的「当前 Bot」。
 * - `/assistant/b/<botId>` 是该 Bot 的落地页，即它的主线；`/assistant` 重定向到主 Bot。
 * - Bot 的电脑开在它主线的右侧栏里（`?computer=1`，见 `assistant/computer-view`）；旧的整页地址
 *   `/assistant/computer` 与 `/assistant/b/<botId>/computer` 转过去。
 * - `/assistant/b/<botId>/t/<threadId>`（含其 `/agent/<id>`）是该 Bot 派出的 Bot 线程（`botOnly`）的线程页：
 *   Bot 线程不进线程侧栏，打开它时留在助手分区、侧栏停在这个 Bot 的「它派出的」。
 * - `/assistant/<threadId>`（旧链接、普通对话）按线程的 `botId` 确定当前 Bot；没有 `botId` 的旧助手对话归主 Bot。
 * - 其它助手路由与线程还不在索引里时为主 Bot。
 * - 房间页 `/assistant/rooms/<roomId>`（M46）不属于任何一个 Bot：「当前 Bot」保持上次所选（侧栏 Bot 条不跳）。
 */
import { useLocation } from "react-router";
import type { Thread } from "../api/client";
import { useIndex } from "../state/stores";

/** 主 Bot 的 id（服务端 `bots.PrimaryID`，迁移出来的主 Bot 固定为它）。 */
export const PRIMARY_BOT_ID = "bot_primary";

/** 助手对话所属的 Bot：没有 `botId` 的旧对话归主 Bot。 */
export function threadBotId(thread: Thread): string {
	return thread.botId ?? PRIMARY_BOT_ID;
}

/** 该 Bot 的落地页（主线）。 */
export function botPath(botId: string): string {
	return `/assistant/b/${encodeURIComponent(botId)}`;
}

/** Bot 线程在派出它的 Bot 下的线程页。 */
export function botThreadPath(botId: string, threadId: string): string {
	return `${botPath(botId)}/t/${encodeURIComponent(threadId)}`;
}

/** 工作线程页的站内地址：Bot 线程（`botOnly` 且有 `originBotId`）在派出它的 Bot 下，其余是 `/t/<id>`。 */
export function workThreadPath(
	thread: Pick<Thread, "id" | "botOnly" | "originBotId">,
): string {
	return thread.botOnly && thread.originBotId
		? botThreadPath(thread.originBotId, thread.id)
		: `/t/${thread.id}`;
}

/**
 * 线程页的地址：助手对话在 Bot 下，Space 对话在 Space 页，其余同 {@link workThreadPath}。直接去这里而不经 `/t/<id>` 转一次，
 * 已经开着的那页就不会重建。Bot 主线有 `/assistant/b/<botId>` 与 `/assistant/<threadId>` 两个地址，`here` 是其中之一时不换。
 */
export function threadPath(thread: Thread, here: string): string {
	if (thread.kind === "assistant") {
		const own = `/assistant/${encodeURIComponent(thread.id)}`;
		return thread.main && here !== own ? botPath(threadBotId(thread)) : own;
	}
	if (thread.kind === "space" && thread.spaceId)
		return `/space/${thread.spaceId}`;
	return workThreadPath(thread);
}

/** 按索引取工作线程页地址；线程还不在索引里时是 `/t/<id>`（线程页到时再规范化）。 */
export function useWorkThreadPath(threadId: string): string {
	return useIndex((s) => {
		const th = s.threads[threadId];
		return th ? workThreadPath(th) : `/t/${threadId}`;
	});
}

/** 线程删除后的落点：Bot 线程回派出它的 Bot 的主线，其余回首页。 */
export function threadHomePath(
	thread: Pick<Thread, "botOnly" | "originBotId"> | undefined,
): string {
	return thread?.botOnly && thread.originBotId
		? botPath(thread.originBotId)
		: "/";
}

/** 主 Bot 没设过头像时的角色（同 orynd `identity.DefaultCharacter`；身份接口读出来就是它）。 */
export const PRIMARY_CHARACTER = "fox";

/** 该 Bot 的电脑：主线右侧栏里的一层。 */
export function botComputerPath(botId: string): string {
	return `${botPath(botId)}?computer=1`;
}

/** 该 Bot 电脑屏上等着你的那件事：同上，请求已经结束时会说一声。 */
export function botAskPath(botId: string): string {
	return `${botComputerPath(botId)}&ask=1`;
}

/** 见 `components/thread/desk-entry`。 */
export const DESKTOP_PARAM = "desktop";

/** 线程桌面上等着你的那件事：打开线程并直接露出桌面。Bot 自己的对话没有桌面，去它的电脑。 */
export function deskAskPath(
	threadId: string,
	thread: Thread | undefined,
): string {
	if (thread?.kind === "assistant") return botAskPath(threadBotId(thread));
	return `${thread ? workThreadPath(thread) : `/t/${threadId}`}?${DESKTOP_PARAM}=1`;
}

/** 某个 Bot 的设置详情地址。 */
export function botSettingsPath(botId: string): string {
	return `/settings/bots/${encodeURIComponent(botId)}`;
}

/** 房间页（M46）。 */
export function roomPath(roomId: string): string {
	return `/assistant/rooms/${encodeURIComponent(roomId)}`;
}

/** 路径是房间页时返回房间 id，否则 null。 */
export function roomRoute(pathname: string): string | null {
	const m = /^\/assistant\/rooms\/([^/]+)\/?$/.exec(pathname);
	return m?.[1] ? decodeURIComponent(m[1]) : null;
}

/**
 * 助手对话的站内地址：专职 Bot 的主线是该 Bot 的落地页 `/assistant/b/<botId>`；
 * 其余（主 Bot 的主线、普通对话）是 `/assistant/<threadId>`（主 Bot 保持原样）。
 */
export function assistantThreadPath(thread: Thread): string {
	const botId = threadBotId(thread);
	return thread.main && botId !== PRIMARY_BOT_ID
		? botPath(botId)
		: `/assistant/${encodeURIComponent(thread.id)}`;
}

/**
 * 助手路由里能直接读出的部分：`/assistant/b/<botId>`（含其 `/computer` 与 Bot 线程页）→ Bot；`/assistant/<threadId>` → 线程；其余 → null。
 */
export function assistantRoute(
	pathname: string,
): { botId: string } | { threadId: string } | null {
	const bot =
		/^\/assistant\/b\/([^/]+)(?:\/computer|\/t\/[^/]+(?:\/agent\/[^/]+)?)?\/?$/.exec(
			pathname,
		);
	if (bot?.[1]) return { botId: decodeURIComponent(bot[1]) };
	const th = /^\/assistant\/([^/]+)\/?$/.exec(pathname);
	if (th?.[1] && th[1] !== "computer" && th[1] !== "b" && th[1] !== "rooms")
		return { threadId: decodeURIComponent(th[1]) };
	return null;
}

/** 最近一次在助手路由里读出的 Bot：房间页沿用它（模块级，跨页面保留）。 */
let lastBotId = PRIMARY_BOT_ID;

/** 当前路由下的 Bot（侧栏 Bot 选择条与对话列表按它过滤）；房间页保持上次所选。 */
export function useCurrentBotId(): string {
	const { pathname } = useLocation();
	const route = assistantRoute(pathname);
	const threadId = route && "threadId" in route ? route.threadId : undefined;
	const ofThread = useIndex((s) => {
		const t = threadId ? s.threads[threadId] : undefined;
		return t?.kind === "assistant" ? threadBotId(t) : undefined;
	});
	if (roomRoute(pathname) !== null) return lastBotId;
	const botId =
		route && "botId" in route ? route.botId : (ofThread ?? PRIMARY_BOT_ID);
	// 只记助手路由里读出的 Bot：别的分区（缺省主 Bot）不覆盖上次所选
	if (pathname.startsWith("/assistant")) lastBotId = botId;
	return botId;
}
