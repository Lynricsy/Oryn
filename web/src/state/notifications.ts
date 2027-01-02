/**
 * 应用内通知（M5 计划 6.2）：最近通知、未读数与 toast。
 * - `load()`：`GET notifications?limit=50`（连接建立 / 重连后各一次，见 AppShell）。
 * - WS `notification` → `onNotification`：页面在前台（`host.isForeground()`）→ toast（6s 自动消失；正停在该线程页、
 *   该助手对话页 `/assistant/<id>`，或专职 Bot 主线的落地页 `/assistant/b/<botId>`（M44），或通知落点的房间页 `/assistant/rooms/<id>`（M46）时不弹）；
 *   浏览器里不在前台 → 有通知权限且本浏览器没有推送订阅时弹系统通知（有订阅时交给 service worker，页面不重复弹）；
 *   没有权限时什么都不弹，回到页面后在铃铛里看到。
 *   桌面壳（M6）里不在前台 → `host.notify` 交给壳弹系统通知（点击直达线程），不碰 `Notification` 与推送订阅。
 * - WS `notifications.read` → `onRead`；`markRead` 先乐观更新再 `POST notifications/read`。
 *   已读目标 `ReadTarget`：`{threadId}` = 该线程，`{id}` = 只这一条（没有线程的系统通知），省略 = 全部。
 *   按目标已读之后都要重新 `load()`：未读数是全库总数，本地只有最近 50 条，乐观扣减算不出其余部分。
 *   `load()` 期间经 WS 到达的通知合并回结果（应答可能早于它们生成）；期间又有已读则丢弃这次应答、再取一次。
 */
import type { TFunction } from "i18next";
import { useStore } from "zustand";
import { createStore } from "zustand/vanilla";
import { api, type Schemas, unwrap } from "../api/client";
import i18n from "../i18n";
import { assistantThreadPath, roomRoute, workThreadPath } from "../lib/bots";
import { gateLine } from "../lib/gate-card";
import { host } from "../lib/host";
import {
	prepareNotificationAvatar,
	resolveNotificationAvatar,
} from "../lib/notification-avatar";
import { withoutNerdIcon } from "../lib/title";
import { indexStore } from "./stores";

/** 对话旁边或侧栏里打开着的线程，和它此刻看不看得见 */
const beside = new Set<{ id: string; inView: () => boolean }>();

/**
 * 在旁边打开一条线程期间登记它：看得见时它提问、完成不再弹提示（那条提示正好盖住它顶上的按钮）。返回撤销。
 * 侧栏收起、窄屏切回聊天时它仍挂着，所以每条通知到达时现问 `inView`。
 */
export function watchThread(id: string, inView: () => boolean): () => void {
	const entry = { id, inView };
	beside.add(entry);
	return () => {
		beside.delete(entry);
	};
}

function besideInView(id: string): boolean {
	for (const e of beside) if (e.id === id && e.inView()) return true;
	return false;
}

/**
 * 正停在这条通知的落点上：线程页、助手对话页，或该线程在助手分区的地址（专职 Bot 的主线是它的落地页、Bot 线程在派出它的 Bot 下）；
 * 没有线程的房间通知（M46，`url = /assistant/rooms/<id>`）停在该房间页时同样算。
 */
function viewingThreadOf(n: AppNotification): boolean {
	const p = location.pathname;
	if (!n.threadId) {
		const room = roomRoute(n.url);
		return room !== null && roomRoute(p) === room;
	}
	if (
		besideInView(n.threadId) ||
		p === `/t/${n.threadId}` ||
		p === `/assistant/${n.threadId}` ||
		p === n.url
	)
		return true;
	const th = indexStore.getState().threads[n.threadId];
	if (!th) return false;
	return (
		p ===
		(th.kind === "assistant" ? assistantThreadPath(th) : workThreadPath(th))
	);
}

export type AppNotification = Schemas["Notification"] & {
	/** 本地已作答，等待服务端确认。记录提交时的等待轮次；无对应工作线程时为 null。 */
	localAnswerFor?: number | null;
};

/** 请求为什么不用答了：别处答过、过期、要清的已经清完。 */
export type GoneWhy = NonNullable<
	Schemas["WsServerNotificationsResolved"]["reason"]
>;

export const TOAST_MS = 6_000;
const LIST_LIMIT = 50;
const MAX_TOASTS = 3;

/** 已读目标：`{threadId}` 标该线程的全部通知，`{id}` 只标这一条；省略 = 全部。 */
export type ReadTarget = { threadId: string } | { id: string };

/** 点开一条通知时该标哪些已读：有线程标整个线程，否则只标这一条。 */
export function readTargetOf(
	n: Pick<AppNotification, "id" | "threadId">,
): ReadTarget {
	return n.threadId ? { threadId: n.threadId } : { id: n.id };
}

/** 与服务端推送按同一 tag 合并：线程或房间 id 末 12 位；其余按种类。 */
export function notificationTag(
	n: Pick<AppNotification, "threadId" | "kind"> & { url?: string },
): string {
	if (n.threadId) return `oryn-${n.threadId.slice(-12)}`;
	const room = n.url && roomRoute(n.url);
	if (room) return `oryn-room-${room.slice(-12)}`;
	return n.kind === "budget" ? "oryn-budget" : "oryn-automations";
}

/** 点开后去的地址：提问卡的通知带上它包含的卡，对话页据此翻到还没答的那张。 */
export function notificationHref(
	n: Pick<AppNotification, "url" | "questionIds">,
): string {
	return n.questionIds ? `${n.url}?question=${n.questionIds.join(",")}` : n.url;
}

/** 要主人先连接或重新授权 Agent 账号的系统通知（服务端 `githubAgentPath`）：列表与浮层据此给按钮；其余为 null。 */
export function agentAccountAction(
	n: Pick<AppNotification, "url">,
): "connectAgent" | "reauthAgent" | null {
	if (n.url === "/settings/git#github-agent") return "connectAgent";
	if (n.url === "/settings/git?reauth=agent#github-agent") return "reauthAgent";
	return null;
}

/** 标题与正文；守门人请求的英文开头换成界面语言，正文为空时用该 kind 的缺省文案（按界面语言；不认识的 kind 为空串）。 */
export function notificationText(
	n: Pick<AppNotification, "kind" | "title" | "body">,
	t: TFunction,
): { title: string; body: string } {
	return {
		title: n.title || t("notify.untitled"),
		body:
			gateLine(n.body, t) ??
			(n.body || t(`notify.kindBody.${n.kind}`, { defaultValue: "" })),
	};
}

export interface NotificationsState {
	items: AppNotification[];
	unread: number;
	toasts: AppNotification[];
	/** 按通知 id 记着为什么不用答了；没说原因的不在里面 */
	goneWhy: Readonly<Record<string, GoneWhy>>;
	loaded: boolean;
	/** 本浏览器已有有效的推送订阅（由设置页与启动检查写入）。 */
	pushActive: boolean;
	load(): Promise<void>;
	onNotification(n: AppNotification): void;
	onRead(target?: ReadTarget): void;
	/**
	 * WS `notifications.resolved` 传服务端解决时间；本页作答成功 / 得到 409 只标记作答轮次。两者都去掉快答入口。
	 * 同样递增 readGeneration：在途的 load() 应答可能早于解决，丢弃后重取。
	 */
	onResolved(
		ids: readonly string[],
		resolution: number | { localAnswerFor: number | null },
		why?: GoneWhy,
	): void;
	markRead(target?: ReadTarget): Promise<void>;
	dismissToast(id: string): void;
	/** 先收着：弹出的停住计时；放出来时重新计时，期间已读、已解决的不再弹。 */
	holdToasts(on: boolean): void;
	setPushActive(on: boolean): void;
}

/** AppShell 注入站内意图导航；已切到公开页时退回整页跳转。 */
let navigateTo: ((url: string) => void) | undefined;

export function setNotificationNavigator(
	fn: (url: string) => void,
): () => void {
	navigateTo = fn;
	return () => {
		if (navigateTo === fn) navigateTo = undefined;
	};
}

/** 记下这些请求为什么不用答了。 */
export function noteGone(ids: readonly string[], why: GoneWhy): void {
	notificationsStore.setState((s) => ({
		goneWhy: {
			...s.goneWhy,
			...Object.fromEntries(ids.map((id) => [id, why])),
		},
	}));
}

const toastTimers = new Map<string, ReturnType<typeof setTimeout>>();
let toastsHeld = false;
/** 露出来满 {@link TOAST_MS} 就收；收着的不计时。 */
function timeToast(id: string): void {
	clearTimeout(toastTimers.get(id));
	if (toastsHeld) toastTimers.delete(id);
	else
		toastTimers.set(
			id,
			setTimeout(
				() => notificationsStore.getState().dismissToast(id),
				TOAST_MS,
			),
		);
}
/** 各个进行中的 `load()` 期间经 WS 到达的通知。 */
const arrivedDuringLoad = new Set<AppNotification[]>();
/** 每次已读（本地或其它设备）加一；`load()` 据此判断应答是否可能已过期。 */
let readGeneration = 0;
/** 多次刷新乱序返回时，只接受比已应用的快照更新的请求。 */
let latestLoad = 0;
let appliedLoad = 0;

/** 系统通知（浏览器、桌面壳）的文字：系统字体画不了 Nerd 字形，标题卡片的 Nerd 图标去掉（服务端推送同样处理）。 */
function systemNotificationText(n: AppNotification): {
	title: string;
	body: string;
} {
	const { title, body } = notificationText(n, i18n.t);
	return { title: withoutNerdIcon(title), body };
}

function showSystemNotification(n: AppNotification) {
	const { title, body } = systemNotificationText(n);
	const sys = new Notification(title, {
		body,
		tag: notificationTag(n),
	});
	sys.onclick = () => {
		window.focus();
		if (navigateTo) navigateTo(notificationHref(n));
		else location.assign(notificationHref(n));
		sys.close();
	};
}

export const notificationsStore = createStore<NotificationsState>(
	(set, get) => {
		/**
		 * 乐观已读：本地列表里命中目标的条目标已读并扣减；有目标时只是近似值，随后由 load() 校正。
		 * 返回本次标的条目、扣掉的未读数与时间戳，供请求失败时撤回。
		 */
		const applyRead = (target: ReadTarget | undefined) => {
			readGeneration++;
			const now = Date.now();
			const s = get();
			const hit = (n: AppNotification) =>
				!target ||
				("id" in target ? n.id === target.id : n.threadId === target.threadId);
			const cleared = new Set<string>();
			const items = s.items.map((n) => {
				if (n.readAt || !hit(n)) return n;
				cleared.add(n.id);
				return { ...n, readAt: now };
			});
			const unread = target ? Math.max(0, s.unread - cleared.size) : 0;
			set({
				items,
				unread,
				toasts: target ? s.toasts.filter((n) => !hit(n)) : [],
			});
			return { cleared, deducted: s.unread - unread, at: now };
		};
		return {
			items: [],
			unread: 0,
			toasts: [],
			goneWhy: {},
			loaded: false,
			pushActive: false,
			load: async () => {
				const request = ++latestLoad;
				const arrived: AppNotification[] = [];
				const gen = readGeneration;
				arrivedDuringLoad.add(arrived);
				let res: Schemas["NotificationList"];
				try {
					res = await unwrap(
						api.GET("/api/v1/notifications", {
							params: { query: { limit: LIST_LIMIT } },
						}),
					);
				} catch {
					// 加载失败只影响铃铛里的历史；实时到达的通知照常显示
					return;
				} finally {
					arrivedDuringLoad.delete(arrived);
				}
				if (request < appliedLoad) return;
				// 请求期间有过已读：应答未必反映它，只由最新请求负责重取。
				if (gen !== readGeneration) {
					if (request === latestLoad) return get().load();
					return;
				}
				appliedLoad = request;
				const ids = new Set<string>();
				const known = get().goneWhy;
				let reasons: Record<string, GoneWhy> | undefined;
				for (const { id, resolvedReason } of res.notifications) {
					ids.add(id);
					// 断线时可能错过撤卡事件。和列表一起补上原因，缺省不抹掉实时消息。
					if (resolvedReason && resolvedReason !== known[id]) {
						reasons ??= { ...known };
						reasons[id] = resolvedReason;
					}
				}
				const extra = arrived.filter((n) => !ids.has(n.id));
				set({
					goneWhy: reasons ?? known,
					items: [...extra, ...res.notifications].slice(0, LIST_LIMIT),
					unread: res.unread + extra.filter((n) => !n.readAt).length,
					loaded: true,
				});
			},
			onNotification: (n) => {
				const s = get();
				const old = s.items.find((x) => x.id === n.id);
				if (old) {
					// 同一条又来：服务端晚一步才认出这是提问，补上了原文和选项。原位换内容，不再提醒；已经答完的不动
					if (old.resolvedAt !== undefined) return;
					// 正在取的列表可能还是旧内容：取到后再取一次
					readGeneration++;
					const { readAt: _, ...fresh } = n;
					const next: AppNotification = {
						...fresh,
						...(old.readAt === undefined ? {} : { readAt: old.readAt }),
						...(old.localAnswerFor === undefined
							? {}
							: { localAnswerFor: old.localAnswerFor }),
					};
					set({ items: s.items.map((x) => (x === old ? next : x)) });
					return;
				}
				for (const list of arrivedDuringLoad) list.push(n);
				set({
					items: [n, ...s.items].slice(0, LIST_LIMIT),
					unread: n.readAt ? s.unread : s.unread + 1,
				});
				// 到达时已读 = 静音线程的待答请求：只进列表供就地作答，不弹任何提示
				if (n.readAt) return;
				if (host.isForeground()) {
					if (viewingThreadOf(n)) return;
					set({ toasts: [...get().toasts, n].slice(-MAX_TOASTS) });
					timeToast(n.id);
					return;
				}
				if (host.kind === "tauri") {
					const base = {
						id: n.id,
						...systemNotificationText(n),
						// 手机上的本地通知只认不带参数的站内路径
						path: n.url.replace(/[?#].*$/, ""),
						timestamp: n.createdAt,
					};
					const avatar = prepareNotificationAvatar(
						resolveNotificationAvatar(n),
						host.platform,
					);
					if (avatar instanceof Promise) {
						void avatar.then(
							(av) => host.notify({ ...base, avatar: av }),
							() =>
								host.notify({
									...base,
									avatar: resolveNotificationAvatar(n),
								}),
						);
					} else {
						host.notify({ ...base, avatar });
					}
					return;
				}
				if (
					typeof Notification !== "undefined" &&
					Notification.permission === "granted" &&
					!s.pushActive
				)
					showSystemNotification(n);
			},
			onResolved: (ids, resolution, why) => {
				readGeneration++;
				if (why) noteGone(ids, why);
				const hit = new Set(ids);
				const patch =
					typeof resolution === "number"
						? { resolvedAt: resolution, localAnswerFor: undefined }
						: resolution;
				set({
					items: get().items.map((n) =>
						hit.has(n.id) && n.resolvedAt === undefined
							? { ...n, ...patch, quickAnswer: undefined }
							: n,
					),
					// 提问卡已经答完或撤回：还没消失的提示一并收掉
					toasts: get().toasts.filter((n) => !(n.questionIds && hit.has(n.id))),
				});
			},
			onRead: (target) => {
				applyRead(target);
				// 移动壳：已读（本机或别处，服务端广播）的线程不再在通知中心里留着已投递的系统通知；单条（无线程）的不清
				if (!target) host.mobile?.clearNotifications();
				else if ("threadId" in target)
					host.mobile?.clearNotifications(target.threadId);
				if (target) void get().load();
			},
			markRead: async (target) => {
				const applied = applyRead(target);
				try {
					await unwrap(
						api.POST("/api/v1/notifications/read", { body: target ?? {} }),
					);
				} catch (e) {
					// 服务端没记下已读：撤回本次乐观已读（期间别处的已读、新到的通知不动），再按服务端权威状态对账；
					// 否则本页一直显示已读、「全部已读」被禁用，用户无从重试
					readGeneration++;
					set({
						items: get().items.map((n) =>
							applied.cleared.has(n.id) && n.readAt === applied.at
								? { ...n, readAt: undefined }
								: n,
						),
						unread: get().unread + applied.deducted,
					});
					await get().load();
					throw e;
				}
				if (target) await get().load();
			},
			dismissToast: (id) => {
				clearTimeout(toastTimers.get(id));
				toastTimers.delete(id);
				set({ toasts: get().toasts.filter((n) => n.id !== id) });
			},
			holdToasts: (on) => {
				if (on === toastsHeld) return;
				toastsHeld = on;
				if (!on) {
					const done = new Set(
						get()
							.items.filter((n) => n.readAt || n.resolvedAt)
							.map((n) => n.id),
					);
					set({ toasts: get().toasts.filter((n) => !done.has(n.id)) });
				}
				for (const n of get().toasts) timeToast(n.id);
			},
			setPushActive: (on) => set({ pushActive: on }),
		};
	},
);

export function useNotifications<T>(selector: (s: NotificationsState) => T): T {
	return useStore(notificationsStore, selector);
}
