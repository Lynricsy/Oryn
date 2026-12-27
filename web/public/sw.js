/*
 * Oryn service worker（M5 计划 6.4）：处理 Web Push 与通知点击；fetch 处理器只接 PWA 分享目标的 `POST /intake`（M52 计划 4.3），
 * 其余请求一律不 `respondWith`，照常走网络（不做离线缓存）。
 * 手写 JS，不经打包；由 `lib/push.ts` 的 registerServiceWorker() 注册为 `/sw.js`。
 *
 * 同源窗口不一定是 Oryn 应用：匿名分享页 `/s/<slug>`、登录 / 配对页都没有站内通知与跳转的接收器。
 * 所以不按「聚焦 / 可见」猜，而是先问：向窗口发 `oryn.probe`（带 MessageChannel 端口），
 * 装了接收器的页面（`lib/push.ts`）应答 `{app: true, toasts}`，`toasts` = 它此刻会自己弹站内提示。
 * - 推送：只有某个聚焦窗口确认 `toasts: true` 才不弹系统通知；没有确认一律弹（Safari 要求每次都弹）。
 * - 点击：只把 `oryn.navigate` 发给确认过的应用窗口（优先聚焦的），页面应答 `{ok: true}` 才算跳转成功；
 *   没有应用窗口、没有应答或聚焦失败 → 新开窗口打开该地址。连续点击只交付最新一条。
 * - 操作按钮：可一触作答的 `input` 载荷带 `actions: [{i, label, role?}]`，按钮数超过浏览器上限
 *   （`Notification.maxActions`）时一个都不显示，免得漏掉「拒绝」。点按钮带 Cookie 调
 *   `POST /api/v1/notifications/{id}/answer`，结果以同 tag 的通知替换原通知（失败时保留原文与按钮）。
 * - 撤回：`{kind: "withdraw", id, tag}` 把仍显示着同一 id、未作答的通知换成「已在别处作答」。
 *   换而不关：推送事件结束时必须留有可见通知，否则 Chrome 会弹「此网站已在后台更新」。
 * - 分享目标：manifest 的 `share_target` 把分享 POST 到 `/intake`（`title`、`text`、`url`、`files`）。这里把表单存进
 *   Cache Storage（存法见 `lib/pwa-intake.ts`），303 到 `/intake?pwa=<id>`，页面取回后删掉；存不下或读不出表单时 303 到
 *   `/intake?lost=1`。没被这里接住（刚安装、worker 未接管）的同一请求由服务端回 303 到 `/intake?lost=1`。
 */

const SAFARI = /^((?!chrome|android).)*safari/i;
const PROBE = "oryn.probe";
const NAVIGATE = "oryn.navigate";
/** 等页面应答的上限：要赶在通知点击的用户激活失效之前（Firefox 只给 1s）聚焦或打开窗口。 */
const REPLY_MS = 250;
const ICON = "/icon-192.png";
/** 与服务端 `pushActions` 一致：2–3 个按钮。 */
const MAX_ACTIONS = 3;
const NOTIFICATION_ID = /^ntf_[0-9A-Za-z]{1,64}$/;
const INTAKE_PATH = "/intake";
const INTAKE_CACHE = "oryn-intake";
const INTAKE_PREFIX = "/__oryn_intake/";
/** 至多存 20 个文件（落点选择页与服务端的上限），其余丢弃。 */
const INTAKE_MAX_FILES = 20;
/** 没被页面取走的分享（例如登录没完成就关了）存满一天后在下一次分享时清掉。 */
const INTAKE_TTL_MS = 24 * 60 * 60 * 1000;

/** 固定文案按浏览器语言（service worker 拿不到界面语言设置）。 */
const TEXT = /^zh\b/i.test(self.navigator.language ?? "")
	? {
			yes: "是",
			no: "否",
			answered: "已作答",
			elsewhere: "已处理过或已过期",
			expired: "已过期，没有执行",
			openThread: "请点按打开线程处理",
			failed: "作答失败，点按打开 Oryn",
		}
	: {
			yes: "Yes",
			no: "No",
			answered: "Answered",
			elsewhere: "Already answered or expired",
			expired: "Expired. Nothing was run.",
			openThread: "Tap to open the thread and respond there.",
			failed: "Couldn't answer. Tap to open Oryn.",
		};

self.addEventListener("install", () => {
	self.skipWaiting();
});

self.addEventListener("activate", (event) => {
	event.waitUntil(self.clients.claim());
});

/** 推送载荷 `{v, id, kind, title, body, url, tag, actions?}` 或撤回 `{v, kind: "withdraw", id, tag}`；解析失败按空对象处理。 */
function payloadOf(event) {
	try {
		return event.data?.json() ?? {};
	} catch {
		return {};
	}
}

/**
 * 载荷里的按钮 → `[{action, title}]`（`action` 为选项序号的字符串）。只认 input 的 2–3 个合法按钮，且不超过
 * 浏览器能显示的数量；否则为空数组（只显示普通通知，点按打开线程）。confirm 的 `role` 按语言显示「是 / 否」。
 */
function actionsOf(d) {
	if (d.kind !== "input" || !Array.isArray(d.actions)) return [];
	const limit = Math.min(self.Notification?.maxActions ?? 0, MAX_ACTIONS);
	if (d.actions.length < 2 || d.actions.length > limit) return [];
	const out = [];
	for (const a of d.actions) {
		if (!Number.isInteger(a?.i) || typeof a.label !== "string" || !a.label)
			return [];
		const title = a.role === "yes" || a.role === "no" ? TEXT[a.role] : a.label;
		out.push({ action: String(a.i), title });
	}
	return out;
}

/**
 * 系统通知的选项。`data` 记下通知 id 与按钮，作答失败时据此恢复；`state` 非空 = 已作答 / 已在别处作答 / 已过期 / 失败后的替换版；
 * `ts` 是载荷里的通知创建时间，同 tag 迟到的更旧通知据此不替换（见 [newerShown]）。
 */
function notificationOptions({ body, tag, url, id, actions, state, ts }) {
	const opts = {
		body,
		tag,
		data: { url, id, actions, state, ts },
		icon: ICON,
		badge: ICON,
	};
	if (actions.length > 0) opts.actions = actions;
	if (state) opts.silent = true;
	return opts;
}

/**
 * 同 tag 上显示着的、比载荷更新（`data.ts` 更大）的通知；没有时为 undefined。服务端失败重试的旧投递可能晚于
 * 同一线程的新通知到达，不能让它替换新通知（及其作答按钮）。载荷没有 `ts` 时不比较。
 */
async function newerShown(d) {
	if (typeof d.tag !== "string" || !Number.isFinite(d.ts)) return undefined;
	const shown = await self.registration.getNotifications({ tag: d.tag });
	return shown.find((n) => Number.isFinite(n.data?.ts) && n.data.ts > d.ts);
}

/**
 * 本 worker 生命周期内收到过撤回的通知 id：作答请求在途时撤回先到、网络失败后到，据此不复活按钮。
 * worker 被回收后清空（撤回与在途作答都在同一个事件的 waitUntil 里，足够覆盖这段窗口）。
 */
const withdrawn = new Set();
const WITHDRAWN_MAX = 200;

/**
 * 撤回：只换掉仍显示着同一 id、还带着按钮的那条（同一线程后来的通知 id 不同，不受影响）。
 * 已作答 / 已在别处作答 / 已过期的替换版不再改动；作答失败的替换版保留了按钮，仍要撤回。
 */
async function withdraw(d) {
	if (typeof d.tag !== "string" || typeof d.id !== "string") return;
	if (withdrawn.size >= WITHDRAWN_MAX) withdrawn.clear();
	withdrawn.add(d.id);
	const shown = await self.registration.getNotifications({ tag: d.tag });
	for (const n of shown) {
		const state = n.data?.state;
		if (
			n.data?.id !== d.id ||
			["answered", "elsewhere", "expired"].includes(state)
		)
			continue;
		await self.registration.showNotification(
			n.title,
			notificationOptions({
				body: TEXT.elsewhere,
				tag: d.tag,
				url: n.data.url ?? "/",
				id: d.id,
				actions: [],
				state: "elsewhere",
				ts: n.data.ts,
			}),
		);
	}
}

/**
 * 点了操作按钮：带 Cookie 作答，再用同 tag 的通知替换原通知显示结果；不打开窗口。
 * 结果是异步回来的，重绘前按 tag 与通知 id 复核：同一线程的新通知（id 不同）已替换它时丢弃结果，
 * 不覆盖新通知；撤回已先到时失败结果也丢弃，不复活按钮。原通知被平台点掉、tag 上什么都没有时照常显示结果。
 */
async function answer(n, action) {
	const data = n.data ?? {};
	const option = Number(action);
	let result = "failed";
	if (NOTIFICATION_ID.test(data.id ?? "") && Number.isInteger(option)) {
		try {
			const res = await self.fetch(`/api/v1/notifications/${data.id}/answer`, {
				method: "POST",
				credentials: "same-origin",
				headers: { "Content-Type": "application/json", "X-Oryn-CSRF": "1" },
				body: JSON.stringify({ option }),
			});
			if (res.ok) result = "answered";
			else if (res.status === 409) {
				const body = await res.json().catch(() => null);
				result = body?.code === "input_expired" ? "expired" : "elsewhere";
			} else if (res.status === 422) result = "openThread";
		} catch {
			// 网络错误：按失败处理
		}
	}
	const failed = result === "failed";
	const shown = await self.registration.getNotifications({ tag: n.tag });
	const same = shown.find((x) => x.data?.id === data.id);
	if (!same && shown.length > 0) return;
	if (
		(failed || result === "openThread") &&
		(withdrawn.has(data.id) ||
			["elsewhere", "expired"].includes(same?.data?.state))
	)
		return;
	await self.registration.showNotification(
		n.title,
		notificationOptions({
			body: failed
				? [n.body, TEXT.failed].filter(Boolean).join("\n")
				: TEXT[result],
			tag: n.tag,
			url: data.url ?? "/",
			id: data.id,
			// 失败时保留按钮可重试；点通知本身仍打开线程
			actions: failed && Array.isArray(data.actions) ? data.actions : [],
			state: result,
			ts: data.ts,
		}),
	);
}

/**
 * 通知点击的落点只允许本站：按 URL 标准相对本站解析（`\` 当 `/`、去掉制表与换行），不同源、无法解析或
 * 不是字符串一律落到 `/`；同源时返回规范化后的路径 + 查询 + 片段（sec F7：`/\evil.example` 会被解析成外站）。
 */
function sameOriginPath(url) {
	if (typeof url !== "string") return "/";
	try {
		const u = new URL(url, self.location.origin);
		// 路径还会交给 openWindow 重新解析，不能变成 //host 或带协议的地址。
		if (u.origin !== self.location.origin || !/^\/(?!\/)/.test(u.pathname))
			return "/";
		return u.pathname + u.search + u.hash;
	} catch {
		return "/";
	}
}

/** 发一条消息并等页面经端口应答；超时或发送失败为 null。 */
function ask(win, message) {
	return new Promise((resolve) => {
		const channel = new MessageChannel();
		const timer = setTimeout(() => done(null), REPLY_MS);
		function done(value) {
			clearTimeout(timer);
			channel.port1.onmessage = null;
			channel.port1.close();
			resolve(value);
		}
		channel.port1.onmessage = (ev) => done(ev.data ?? null);
		try {
			win.postMessage(message, [channel.port2]);
		} catch {
			done(null);
		}
	});
}

/** 并发探询；按聚焦优先、同档按 matchAll 的最近聚焦顺序取第一个符合条件的应用，不等后面的窗口。 */
async function firstApp(windows, requireToasts = false) {
	const probes = windows.map((win) => ({
		win,
		reply: ask(win, { type: PROBE }),
	}));
	probes.sort((a, b) => Number(b.win.focused) - Number(a.win.focused));
	for (const { win, reply } of probes) {
		const answer = await reply;
		if (answer?.app === true && (!requireToasts || answer.toasts === true))
			return win;
	}
}

/** 分享 id：`<创建时间的 36 进制>-<随机串>`，清理时按前缀判定过期，不用读 meta。 */
function intakeId() {
	const rand = Array.from(self.crypto.getRandomValues(new Uint8Array(9)))
		.map((b) => b.toString(16).padStart(2, "0"))
		.join("");
	return `${Date.now().toString(36)}-${rand}`;
}

/** 删掉同一份分享的全部条目（`id` 为 null 时删掉存满一天的全部分享）。 */
async function dropIntakes(cache, id) {
	const now = Date.now();
	const keys = await cache.keys();
	await Promise.all(
		keys
			.filter((k) => {
				const path = new URL(k.url).pathname;
				if (!path.startsWith(INTAKE_PREFIX)) return false;
				const kid = path.slice(INTAKE_PREFIX.length).split("/")[0];
				if (id !== null) return kid === id;
				const born = Number.parseInt(kid.split("-")[0], 36);
				return !(now - born < INTAKE_TTL_MS);
			})
			.map((k) => cache.delete(k)),
	);
}

/** 把分享表单存进 Cache Storage，303 到取回页；任何一步失败都清掉半截并 303 到 `lost=1`。 */
async function stashIntake(request) {
	const to = (query) =>
		Response.redirect(`${self.location.origin}${INTAKE_PATH}?${query}`, 303);
	let cache = null;
	let id = null;
	try {
		const form = await request.formData();
		const field = (name) => {
			const v = form.get(name);
			return typeof v === "string" ? v : "";
		};
		// 没选文件的空文件域在表单里是一个无名、零字节的文件
		const all = form
			.getAll("files")
			.filter((f) => typeof f !== "string" && (f.name || f.size > 0));
		const files = all.slice(0, INTAKE_MAX_FILES);
		cache = await self.caches.open(INTAKE_CACHE);
		await dropIntakes(cache, null);
		id = intakeId();
		const base = `${self.location.origin}${INTAKE_PREFIX}${id}/`;
		for (const [i, f] of files.entries())
			await cache.put(
				`${base}${i}`,
				new Response(f, {
					headers: {
						"content-type": f.type || "application/octet-stream",
						"x-oryn-name": encodeURIComponent(f.name),
					},
				}),
			);
		// meta 最后写：页面只认有 meta 的分享，半截的不会被取到
		await cache.put(
			`${base}meta`,
			new Response(
				JSON.stringify({
					createdAt: Date.now(),
					title: field("title"),
					text: field("text"),
					url: field("url"),
					files: files.length,
					// 超出个数上限没存的文件名，页面列为「超过文件个数上限」
					dropped: all.slice(INTAKE_MAX_FILES).map((f) => f.name),
				}),
				{ headers: { "content-type": "application/json" } },
			),
		);
		return to(`pwa=${id}`);
	} catch {
		if (cache && id) await dropIntakes(cache, id).catch(() => undefined);
		return to("lost=1");
	}
}

self.addEventListener("fetch", (event) => {
	const req = event.request;
	if (req.method !== "POST") return;
	let url;
	try {
		url = new URL(req.url);
	} catch {
		return;
	}
	if (url.origin !== self.location.origin || url.pathname !== INTAKE_PATH)
		return;
	event.respondWith(stashIntake(req));
});

self.addEventListener("push", (event) => {
	const d = payloadOf(event);
	event.waitUntil(
		(async () => {
			if (d.kind === "withdraw") return withdraw(d);
			if (!SAFARI.test(self.navigator.userAgent)) {
				const windows = await self.clients.matchAll({
					type: "window",
					includeUncontrolled: true,
				});
				if (
					await firstApp(
						windows.filter((w) => w.focused),
						true,
					)
				)
					return;
			}
			const newer = await newerShown(d);
			if (newer) {
				// 不弹旧的；Safari 要求每次推送都显示通知（否则吊销订阅），静默重显更新的那条
				if (SAFARI.test(self.navigator.userAgent)) {
					const opts = notificationOptions({
						body: newer.body ?? "",
						tag: d.tag,
						url: newer.data.url ?? "/",
						id: newer.data.id,
						actions: Array.isArray(newer.data.actions)
							? newer.data.actions
							: [],
						state: newer.data.state,
						ts: newer.data.ts,
					});
					opts.silent = true;
					await self.registration.showNotification(newer.title, opts);
				}
				return;
			}
			await self.registration.showNotification(
				d.title || "Oryn",
				notificationOptions({
					body: d.body ?? "",
					tag: d.tag,
					url: d.url ?? "/",
					id: typeof d.id === "string" ? d.id : undefined,
					actions: actionsOf(d),
					ts: Number.isFinite(d.ts) ? d.ts : undefined,
				}),
			);
		})(),
	);
});

let latestClick = 0;

async function openNotification(url, click) {
	const windows = await self.clients
		.matchAll({ type: "window", includeUncontrolled: true })
		.catch(() => []);
	if (click !== latestClick) return;
	const target = await firstApp(windows);
	if (click !== latestClick) return;
	if (target) {
		const reply = await ask(target, { type: NAVIGATE, url });
		if (click !== latestClick) return;
		if (reply?.ok === true) {
			try {
				return await target.focus();
			} catch {
				// 确认跳转后窗口仍可能被关闭；只为最新点击兜底。
				if (click !== latestClick) return;
			}
		}
	}
	return self.clients.openWindow(url);
}

self.addEventListener("notificationclick", (event) => {
	if (event.action) {
		event.waitUntil(answer(event.notification, event.action));
		return;
	}
	event.notification.close();
	const url = sameOriginPath(event.notification.data?.url ?? "/");
	event.waitUntil(openNotification(url, ++latestClick));
});
