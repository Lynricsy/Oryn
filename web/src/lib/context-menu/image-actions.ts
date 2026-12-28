/**
 * 图片的上下文菜单组：复制图片（剪贴板只收 PNG，其它格式先转一次）、下载、分享（交给系统分享面板，M52）、
 * 引用到输入框（作为附件）。
 */
import i18n from "../../i18n";
import { enqueueComposerFiles } from "../../state/composer-drafts";
import { showToast } from "../../state/toasts";
import { uiStore } from "../../state/ui";
import { setFileOrigin } from "../../state/withheld";
import { type ChatImageOrigin, originOfChatImage } from "../chat-image-origin";
import { readImageBlob } from "../image-blob";
import { openShareSheet } from "../share-sheet";
import type { MenuGroup } from "./types";

async function toPng(blob: Blob): Promise<Blob> {
	if (blob.type === "image/png") return blob;
	const bitmap = await createImageBitmap(blob);
	const canvas = document.createElement("canvas");
	canvas.width = bitmap.width;
	canvas.height = bitmap.height;
	canvas.getContext("2d")?.drawImage(bitmap, 0, 0);
	bitmap.close();
	return new Promise((resolve, reject) =>
		canvas.toBlob(
			(png) => (png ? resolve(png) : reject(new Error("toBlob failed"))),
			"image/png",
		),
	);
}

/** 扩展名：取自 blob 类型或 data: 头，缺省 png。 */
function extOf(src: string, type: string): string {
	const mime = type || /^data:([^;,]+)/.exec(src)?.[1] || "";
	const sub = mime.split("/")[1]?.split("+")[0];
	return sub && /^[a-z0-9]+$/.test(sub)
		? sub === "jpeg"
			? "jpg"
			: sub
		: "png";
}

function failed() {
	showToast({ text: i18n.t("contextMenu.copyFailed"), tone: "err" });
}

export function canCopyImage(): boolean {
	return (
		typeof ClipboardItem !== "undefined" &&
		typeof navigator.clipboard?.write === "function"
	);
}

/**
 * 把图片源转成 PNG 写入剪贴板；失败抛出异常由调用方提示。
 * WebKit 只认用户手势里同步发起的 clipboard.write：先交出 Promise<Blob>，取到并转好再兑现。
 */
export async function copyImageToClipboard(src: string): Promise<void> {
	await copyPng(readImageBlob(src).then(toPng));
}

export async function copyPng(png: Promise<Blob>): Promise<void> {
	await navigator.clipboard.write([new ClipboardItem({ "image/png": png })]);
}

/** 点一个 `<a download>` 下载 href。 */
function save(href: string, filename: string): void {
	const a = document.createElement("a");
	a.href = href;
	a.download = filename;
	document.body.append(a);
	a.click();
	a.remove();
}

/** 浏览器认 download 属性的地址：同源、data:、blob:。跨源地址的 download 会被忽略，退化成在当前页打开。 */
function sameOriginSrc(src: string): boolean {
	try {
		const url = new URL(src, location.href);
		return (
			url.protocol === "data:" ||
			url.protocol === "blob:" ||
			url.origin === location.origin
		);
	} catch {
		return false;
	}
}

/**
 * 触发浏览器下载图片；未提供文件名时按时间戳与推断扩展名生成。跨源图片读不到字节（页面 CSP 的 `connect-src 'self'`），
 * 在新标签页打开原图，不让应用页被导航走。
 */
export function downloadImage(src: string, filename?: string): void {
	if (!sameOriginSrc(src)) {
		window.open(src, "_blank", "noopener");
		return;
	}
	const type = /^data:([^;,]+)/.exec(src)?.[1] ?? "";
	save(src, filename?.trim() || `image-${Date.now()}.${extOf(src, type)}`);
}

export function imageGroup(
	src: string,
	askThreadId: string | null,
	origin?: ChatImageOrigin,
	/** 图片的真实文件名（知道时给）：下载与分享用它 */
	filename?: string,
): MenuGroup {
	const items: MenuGroup["items"] = [];
	if (canCopyImage())
		items.push({
			key: "copyImage",
			icon: "image",
			label: i18n.t("contextMenu.copyImage"),
			onSelect: () => void copyImageToClipboard(src).catch(failed),
		});
	items.push({
		key: "download",
		icon: "download",
		label: i18n.t("contextMenu.downloadImage"),
		onSelect: () => downloadImage(src, filename),
	});
	items.push({
		key: "shareImage",
		icon: "systemShare",
		label: i18n.t("shareSheet.action"),
		onSelect: () =>
			void readImageBlob(src).then(
				(blob) =>
					openShareSheet({
						files: [
							{
								name:
									filename || `image-${Date.now()}.${extOf(src, blob.type)}`,
								blob,
							},
						],
					}),
				() => showToast({ text: i18n.t("shareSheet.failed"), tone: "err" }),
			),
	});
	if (askThreadId)
		items.push({
			key: "attach",
			icon: "attach",
			label: i18n.t("contextMenu.insert"),
			onSelect: () =>
				void readImageBlob(src).then(
					async (blob) => {
						const file = new File(
							[blob],
							`image-${Date.now()}.${extOf(src, blob.type)}`,
							{ type: blob.type || "image/png" },
						);
						setFileOrigin(file, await originOfChatImage(src, origin));
						enqueueComposerFiles(askThreadId, [file]);
						uiStore.getState().setThreadTab("agent");
					},
					(e: unknown) =>
						showToast({
							text: e instanceof Error ? e.message : String(e),
							tone: "err",
						}),
				),
		});
	return { key: "image", items };
}
