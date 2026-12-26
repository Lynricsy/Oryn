/**
 * 下载提示：点下载到浏览器或壳真正开始收文件之间可能要等好几秒（服务端要先从 orb 取到文件），大文件又要下很久，
 * 没有提示看着像没点上。
 * - 点任何指向本站的 `<a download>`（包括代码里临时建的）：立刻提示「正在准备下载」，几秒后消失，之后由浏览器或系统显示进度。
 * - 桌面壳没有浏览器自带的下载列表：壳经 `oryn:host` 推 `{type: "download", id, state, …}`，`started`（带 `name`、`url`）
 *   之后提示一直留着，`progress`（约每 0.5 秒，带 `received`、`total`）更新百分比与速度，直到 `done` 或 `failed`。
 *   旧壳不发这些事件，只有点击时的提示。
 * - iOS 壳（bridge ≥ 23）下完弹系统分享面板，此时是 `ready`，选完去处才是 `done`；关掉面板是 `dismissed`，收起提示。
 *   更旧的 iOS 壳下不了，不提示。
 * `blob:` / `data:` 的内容已在页面里，点了就存好，不提示（壳只在失败时推）。
 */
import i18n from "../i18n";
import { dismissToast, showToast, toastsStore } from "../state/toasts";
import { formatBytes } from "./format";
import { HOST_EVENT } from "./host";

/** 速度取最近这么久的平均，数字不乱跳。 */
const SPEED_WINDOW_MS = 3_000;

interface Download {
	name: string;
	/** 0 = 不知道。 */
	total: number;
	/** 壳拿不到总大小时去问的地址；问过就清掉。 */
	url: string | null;
	samples: { at: number; received: number }[];
}

/**
 * 问服务端文件有多大（macOS 壳拿不到）：下载接口只收 GET，用只要一个字节的范围请求，从 `Content-Range` 读总大小；
 * 不支持范围的接口会整份返回，读到响应头就中止。问不到回 0。
 */
async function askTotal(url: string): Promise<number> {
	const stop = new AbortController();
	try {
		const res = await fetch(url, {
			headers: { Range: "bytes=0-0" },
			signal: stop.signal,
		});
		if (!res.ok) return 0;
		const size =
			res.status === 206
				? res.headers.get("Content-Range")?.split("/")[1]
				: res.headers.get("Content-Length");
		return Number(size) || 0;
	} catch {
		return 0;
	} finally {
		stop.abort();
	}
}

/** iOS 壳从这个版本起能下载。 */
const IOS_DOWNLOAD_BRIDGE = 23;

/** 装上点击与壳事件的监听；返回卸载函数。 */
export function installDownloadNotice(win: Window): () => void {
	const shell = win.__ORYN_HOST__;
	const canDownload =
		shell?.kind !== "tauri" ||
		shell.platform !== "ios" ||
		(shell.bridge ?? 0) >= IOS_DOWNLOAD_BRIDGE;
	const active = new Map<number, Download>();

	const onClick = (ev: MouseEvent) => {
		const a = (ev.target as Element | null)?.closest?.("a[download]");
		if (!(a instanceof HTMLAnchorElement)) return;
		// 跨源地址的 download 不生效（退化成普通导航）；blob: 的 origin 也是本站，另按协议排除
		if (a.origin !== win.location.origin || !/^https?:$/.test(a.protocol))
			return;
		const { href, download: name } = a;
		// 捕获阶段先看到点击：等整个派发结束，才知道有没有被别的处理函数拦下
		setTimeout(() => {
			if (ev.defaultPrevented) return;
			showToast({
				id: `download:${href}`,
				text: name
					? i18n.t("toasts.downloadPreparing", { name })
					: i18n.t("toasts.downloadPreparingUnnamed"),
			});
		}, 0);
	};

	const onProgress = (id: number, received: number, total: unknown) => {
		const d = active.get(id);
		const toastId = `download#${id}`;
		// 主人关掉了提示就不再弹回来，等结果出来再说
		if (!d || !toastsStore.getState().toasts.some((x) => x.id === toastId))
			return;
		if (typeof total === "number") d.total = total;
		else if (d.url) {
			void askTotal(d.url).then((n) => {
				d.total = n;
			});
			d.url = null;
		}
		const at = performance.now();
		// 引擎断线后从头重下：速度重新起算
		if (received < (d.samples.at(-1)?.received ?? 0)) d.samples = [];
		d.samples.push({ at, received });
		// 留一个窗口外的样本作起点
		while (d.samples[1] && at - d.samples[1].at >= SPEED_WINDOW_MS)
			d.samples.shift();
		const first = d.samples[0];
		const parts = [formatBytes(received)];
		const ratio = d.total > 0 ? Math.min(received / d.total, 1) : null;
		if (ratio !== null) {
			parts[0] += ` / ${formatBytes(d.total)}`;
			parts.unshift(`${Math.floor(ratio * 100)}%`);
		}
		if (first && at > first.at)
			parts.push(
				`${formatBytes(((received - first.received) * 1000) / (at - first.at))}/s`,
			);
		showToast({
			id: toastId,
			text: i18n.t("toasts.downloading", { name: d.name }),
			busy: true,
			progress: { detail: parts.join(" · "), ratio },
		});
	};

	const onHost = (ev: Event) => {
		const d = (ev as CustomEvent<unknown>).detail as {
			type?: unknown;
			id?: unknown;
			state?: unknown;
			name?: unknown;
			url?: unknown;
			received?: unknown;
			total?: unknown;
		} | null;
		if (d?.type !== "download" || typeof d.id !== "number") return;
		if (d.state === "progress") {
			if (typeof d.received === "number") onProgress(d.id, d.received, d.total);
			return;
		}
		if (typeof d.name !== "string") return;
		const { name } = d;
		// 点击时的提示由壳的状态接手
		if (typeof d.url === "string") dismissToast(`download:${d.url}`);
		const id = `download#${d.id}`;
		if (d.state === "started") {
			active.set(d.id, {
				name,
				total: 0,
				url: typeof d.url === "string" ? d.url : null,
				samples: [],
			});
			showToast({
				id,
				text: i18n.t("toasts.downloading", { name }),
				busy: true,
			});
			return;
		}
		active.delete(d.id);
		if (d.state === "done")
			showToast({ id, text: i18n.t("toasts.downloaded", { name }) });
		else if (d.state === "failed")
			showToast({
				id,
				text: i18n.t("toasts.downloadFailed", { name }),
				tone: "err",
			});
		else if (d.state === "ready")
			showToast({
				id,
				text: i18n.t("toasts.downloadReady", { name }),
				busy: true,
			});
		else if (d.state === "dismissed") dismissToast(id);
	};

	if (canDownload) win.addEventListener("click", onClick, true);
	win.addEventListener(HOST_EVENT, onHost);
	return () => {
		win.removeEventListener("click", onClick, true);
		win.removeEventListener(HOST_EVENT, onHost);
	};
}
