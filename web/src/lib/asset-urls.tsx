/**
 * 转录里资源（图片 blob、附件）的地址：站内走私有接口；匿名分享页（`/s/<slug>`）用 Provider 换成公开接口，
 * 同一套转录渲染因此能原样跑在不登录的页面上。
 */
import { createContext, useContext } from "react";
import { blobUrl, faviconUrl } from "../api/client";
import { assistantFileContentUrl } from "../api/library-queries";
import { attachmentContentUrl } from "./attachments";

export interface AssetUrls {
	/** 转录图片 `blob:sha256:<hex>` 的读取地址。 */
	blob(sha256: string): string;
	/** 附件地址；`inline` 为 true 时请求栅格图内联预览，否则下载；null = 不可访问（芯片只显示名称）。 */
	attachment(id: string, inline?: boolean): string | null;
	/** 助手文件库里的文件（发给全局助手的附件）；`inline` 同上，null = 不可访问。 */
	library(id: string, inline?: boolean): string | null;
	/** 站点标记的网站图标（控制面代取）；null = 不取图标，只显示首字母方块。 */
	favicon(host: string): string | null;
}

/** 站内（已登录）地址。 */
export const PRIVATE_ASSET_URLS: AssetUrls = {
	blob: blobUrl,
	attachment: (id, inline) => attachmentContentUrl(id, inline),
	library: assistantFileContentUrl,
	favicon: faviconUrl,
};

export const AssetUrlContext = createContext<AssetUrls>(PRIVATE_ASSET_URLS);

export function useAssetUrls(): AssetUrls {
	return useContext(AssetUrlContext);
}
