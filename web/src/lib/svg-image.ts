/**
 * 对话里的 SVG：控制面的 blob 与附件接口从不内联 SVG（直接打开会成为活动文档），所以取回文本、清洗后作 `data:`
 * 图片放进 `<img>`——那里的 SVG 不执行脚本、不加载外部资源。
 */
import { useEffect, useState } from "react";
import { rawFetch } from "../api/client";
import { sanitizeSvgMarkup } from "./ask-form";
import { imageSrc } from "./image-src";

export function isSvg(mimeType: string): boolean {
	return /^\s*image\/svg\+xml\s*(?:;|$)/i.test(mimeType);
}

function toDataUrl(markup: string): string | null {
	const clean = sanitizeSvgMarkup(markup);
	return (
		clean && `data:image/svg+xml;charset=utf-8,${encodeURIComponent(clean)}`
	);
}

/** 取回一个 SVG 并转成可以放进 `<img>` 的 `data:` 地址；取不到或清洗后不成图时抛出。 */
export async function loadSvg(url: string): Promise<string> {
	const src = toDataUrl(await (await rawFetch(url)).text());
	if (!src) throw new Error("svg rejected");
	return src;
}

function inlineSvg(base64: string): string | null {
	try {
		const bytes = Uint8Array.from(atob(base64), (c) => c.charCodeAt(0));
		return toDataUrl(new TextDecoder().decode(bytes));
	} catch {
		return null;
	}
}

/** 一张待显示的图：`svgUrl` 给出时要先取回，否则 `src` 就是地址（null = 内容取不出来）。 */
export type ImageRef = { src: string | null } | { svgUrl: string };

/** 消息或工具结果里的图片块；类型不支持时返回 null。 */
export function imageRefOf(
	img: { data: string; mimeType: string },
	blob: (sha256: string) => string,
): ImageRef | null {
	if (!isSvg(img.mimeType)) {
		const src = imageSrc(img.data, img.mimeType, blob);
		return src === null ? null : { src };
	}
	const sha = /^blob:sha256:([0-9a-f]{64})$/.exec(img.data)?.[1];
	return sha ? { svgUrl: blob(sha) } : { src: inlineSvg(img.data) };
}

/** 各张图此刻可用的地址，与 `refs` 一一对应：undefined = 还在取，null = 取不到或类型不支持。 */
export function useImageSources(
	refs: readonly (ImageRef | null)[],
): (string | null | undefined)[] {
	const [loaded, setLoaded] = useState<ReadonlyMap<string, string | null>>(
		() => new Map(),
	);
	const wanted = refs
		.flatMap((r) => (r && "svgUrl" in r ? [r.svgUrl] : []))
		.join("\n");
	useEffect(() => {
		if (!wanted) return;
		let alive = true;
		for (const url of new Set(wanted.split("\n")))
			loadSvg(url)
				.catch(() => null)
				.then((src) => {
					if (alive) setLoaded((prev) => new Map(prev).set(url, src));
				});
		return () => {
			alive = false;
		};
	}, [wanted]);
	return refs.map((r) =>
		r === null ? null : "svgUrl" in r ? loaded.get(r.svgUrl) : r.src,
	);
}
