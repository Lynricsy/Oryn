/**
 * 下载提示：点下载到浏览器或壳真正开始收文件之间可能要等好几秒（服务端要先从 orb 取到文件），大文件又要下很久，
 * 没有提示看着像没点上。
 * - 点任何指向本站的 `<a download>`（包括代码里临时建的）：立刻提示「正在准备下载」，几秒后消失，之后由浏览器或系统显示进度。
 * - 桌面壳没有浏览器自带的下载列表：壳经 `oryn:host` 推 `{type: "download", id, state, name, url}`，
 *   开始后提示一直留着，直到完成或失败。旧壳不发这个事件，只有点击时的提示。
 * `blob:` / `data:` 的内容已在页面里，点了就存好，不提示（壳只在失败时推）。iOS 壳没有下载处理器，也不提示。
 */
import i18n from "../i18n";
import { dismissToast, showToast } from "../state/toasts";
import { HOST_EVENT } from "./host";

/** 装上点击与壳事件的监听；返回卸载函数。 */
export function installDownloadNotice(win: Window): () => void {
	const shell = win.__ORYN_HOST__;
	const ios = shell?.kind === "tauri" && shell.platform === "ios";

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

	const onHost = (ev: Event) => {
		const d = (ev as CustomEvent<unknown>).detail as {
			type?: unknown;
			id?: unknown;
			state?: unknown;
			name?: unknown;
			url?: unknown;
		} | null;
		if (
			d?.type !== "download" ||
			typeof d.id !== "number" ||
			typeof d.name !== "string"
		)
			return;
		const { name } = d;
		// 点击时的提示由壳的状态接手
		if (typeof d.url === "string") dismissToast(`download:${d.url}`);
		const id = `download#${d.id}`;
		if (d.state === "started")
			showToast({
				id,
				text: i18n.t("toasts.downloading", { name }),
				busy: true,
			});
		else if (d.state === "done")
			showToast({ id, text: i18n.t("toasts.downloaded", { name }) });
		else if (d.state === "failed")
			showToast({
				id,
				text: i18n.t("toasts.downloadFailed", { name }),
				tone: "err",
			});
	};

	if (!ios) win.addEventListener("click", onClick, true);
	win.addEventListener(HOST_EVENT, onHost);
	return () => {
		win.removeEventListener("click", onClick, true);
		win.removeEventListener(HOST_EVENT, onHost);
	};
}
