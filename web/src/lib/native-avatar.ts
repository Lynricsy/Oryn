/**
 * 身份头像 → 原生工具钮的圆形头像（`NativeAvatar`，iOS 原生页头 bridge ≥ 21）。与网页 `AvatarTile` 同样三种来源：
 * - 上传的图片：在 WebView 里居中裁成 `NATIVE_AVATAR_PX` 见方的 PNG（36pt 圆钮按 3 倍屏画），原生按圆形裁；
 * - 选的字形：emoji 等系统字体画得了的原样给 `glyph`；Nerd Font 私有区字形先画成模板图给 `mask`（见 nerd-mask.ts）；
 * - 没设置：`sparkles`（网页是 sparkle 标记）。
 * 图片还在画、或 Nerd 字形的模板图还没好（或画不出）时为 null：调用方这时不交给原生，网页自己的头像钮照常显示。
 */
import { useEffect, useState } from "react";
import type { Schemas } from "../api/client";
import type { NativeAvatar } from "./host";
import { rasterizeAvatar } from "./native-tab-bar";
import { useNerdMask } from "./nerd-mask";
import { isNerdGlyph } from "./title";

/** 头像图片的边长（像素）：壳（`AVATAR_PX`）与原生（`HeaderMaskCache.avatarPx`）只收这个尺寸的 PNG，改动要三处一起改。 */
export const NATIVE_AVATAR_PX = 108;

/** 未设置头像时的 SF Symbol（与原生底栏的助手项一致）。 */
const DEFAULT_SYMBOL = "sparkles";

/** 同一张图只画一次（换对话再回来不重画）；头像很少，留最近几张即可。 */
const rasters = new Map<string, Promise<string | null>>();
const RASTER_KEEP = 8;

function raster(src: string): Promise<string | null> {
	let p = rasters.get(src);
	if (!p) {
		if (rasters.size >= RASTER_KEEP) rasters.clear();
		p = rasterizeAvatar(src, NATIVE_AVATAR_PX);
		rasters.set(src, p);
	}
	return p;
}

/** `on` 为真时把身份头像换成原生头像；不可用或还没准备好为 null。 */
export function useNativeAvatar(
	identity: Schemas["AvatarIdentity"] | undefined,
	on: boolean,
): NativeAvatar | null {
	const image = on ? identity?.avatarImage : undefined;
	const icon = image ? undefined : identity?.avatarIcon;
	const mask = useNerdMask(icon, on);
	const [done, setDone] = useState<{ src: string; png: string | null }>();
	useEffect(() => {
		if (!image) return;
		let live = true;
		void raster(image).then((png) => {
			if (live) setDone({ src: image, png });
		});
		return () => {
			live = false;
		};
	}, [image]);
	if (!on) return null;
	if (image) {
		if (done?.src !== image) return null;
		// 解不出来的图片（理论上不会：服务端只收 png / webp / jpeg）退到默认图形，不留空白
		return done.png ? { image: done.png } : { symbol: DEFAULT_SYMBOL };
	}
	if (icon) {
		if (!isNerdGlyph(icon)) return { glyph: icon };
		return mask ? { mask } : null;
	}
	return { symbol: DEFAULT_SYMBOL };
}
