/**
 * 取图片源的字节（标注、复制、分享、引用到输入框共用）。
 *
 * 页面的 CSP 是 `connect-src 'self'`：`<img>` 能显示的 `blob:` 与 `data:` 地址不能再 `fetch`，外站图片也读不到字节。
 * 本机的图片因此不经网络层：`data:` 就地解码，`blob:` 从建地址时登记的 Blob 里取。会被 `<img>` 显示、之后可能还要
 * 读字节的对象地址都经 `createImageUrl` / `revokeImageUrl` 建与释放。
 */
import i18n from "../i18n";

const local = new Map<string, Blob>();

/** 给本机图片建对象地址，并登记字节供 `readImageBlob` 取用；用完必须 `revokeImageUrl`。 */
export function createImageUrl(blob: Blob): string {
	const url = URL.createObjectURL(blob);
	local.set(url, blob);
	return url;
}

export function revokeImageUrl(url: string): void {
	local.delete(url);
	URL.revokeObjectURL(url);
}

function decodeDataUrl(src: string): Blob {
	const comma = src.indexOf(",");
	const meta = src.slice("data:".length, comma);
	const type = meta.split(";", 1)[0] ?? "";
	const body = src.slice(comma + 1);
	if (!/;\s*base64$/i.test(meta))
		return new Blob([decodeURIComponent(body)], { type });
	const bin = atob(body);
	const bytes = new Uint8Array(bin.length);
	for (let i = 0; i < bin.length; i++) bytes[i] = bin.charCodeAt(i);
	return new Blob([bytes], { type });
}

/** 读取失败时抛出的错误带可直接给主人看的原因。 */
export async function readImageBlob(src: string): Promise<Blob> {
	if (src.startsWith("data:")) return decodeDataUrl(src);
	if (src.startsWith("blob:")) {
		const blob = local.get(src);
		if (!blob) throw new Error(i18n.t("imageRead.gone"));
		return blob;
	}
	if (new URL(src, location.href).origin !== location.origin)
		throw new Error(i18n.t("imageRead.external"));
	let res: Response;
	try {
		res = await fetch(src, { credentials: "same-origin" });
	} catch {
		throw new Error(i18n.t("imageRead.network"));
	}
	if (!res.ok)
		throw new Error(i18n.t("imageRead.http", { status: res.status }));
	return res.blob();
}
