/**
 * 不自动加载的媒体（Space 协调者的对话）：协调者读得到不可信的线程内容，正文里的外部地址一旦自动加载，就会暴露主人的
 * IP，网址本身也能把信息带出去。`HoldExternalMediaContext` 为真时，外部图片、视频、音频先显示成带域名的占位，主人点了才在
 * 新标签打开；点之前不发任何请求。用按钮而不是链接，浏览器不会对它做 DNS 预取或预连接。
 *
 * 站内地址只放行 blob（快照、转录里的图片）：其余站内地址会带着主人的登录态去取别的线程的文件，按不能显示处理。
 */
import { createContext, type ReactNode, useCallback, useContext } from "react";
import { useTranslation } from "react-i18next";
import { useAssetUrls } from "../../lib/asset-urls";
import type { MediaKind } from "../../lib/embed-target";
import { Icon, type IconName } from "../ui/icons";

export const KIND_ICON: Record<MediaKind, IconName> = {
	image: "image",
	video: "videoCamera",
	audio: "waveform",
};

export const HoldExternalMediaContext = createContext(false);

/** 链接文字里的媒体：占位不做成按钮，点击仍走外层链接。 */
export const InLinkContext = createContext(false);

/** Space 协调者的回复里不能显示的媒体：同一句说明，不写路径，也不说文件是否存在。 */
export function MediaBlocked({
	kind,
	label,
}: {
	kind: MediaKind;
	label: string;
}): ReactNode {
	const { t } = useTranslation();
	return (
		<span data-embed-media="blocked" className="md-embed-missing">
			<Icon name={KIND_ICON[kind]} size={14} className="shrink-0" />
			<span>
				{label
					? t("embed.libraryOnlyNamed", { name: label })
					: t("embed.libraryOnly")}
			</span>
		</span>
	);
}

function ExternalMedia({
	kind,
	label,
	url,
}: {
	kind: MediaKind;
	label: string;
	url: URL;
}): ReactNode {
	const { t } = useTranslation();
	const inLink = useContext(InLinkContext);
	const what = {
		image: t("embed.externalImage"),
		video: t("embed.externalVideo"),
		audio: t("embed.externalAudio"),
	}[kind];
	const body = (
		<>
			<Icon name={KIND_ICON[kind]} size={14} className="shrink-0" />
			<span className="md-embed-held-text">
				{label && <span>{label}</span>}
				<span className="text-faint">{what}</span>
				{/* 域名完整显示、可以折行：截断会藏住真正的主域名 */}
				<span className="md-embed-held-host">{url.host}</span>
			</span>
		</>
	);
	if (inLink)
		return (
			<span data-embed-media="held" className="md-embed-held">
				{body}
			</span>
		);
	return (
		<button
			type="button"
			data-embed-media="held"
			className="md-embed-held"
			title={t("embed.openExternal", { url: url.href })}
			onClick={() => window.open(url.href, "_blank", "noopener,noreferrer")}
		>
			{body}
			<Icon name="external" size={12} className="shrink-0 text-faint" />
		</button>
	);
}

/**
 * 判断 `url` 能不能直接加载：返回 null 时照常加载，否则返回代替它的占位。
 * 按浏览器解析后的地址判断，`//host`、`/\host` 一类写法同样算外部。
 */
export function useHeldMedia(): (
	url: string,
	kind: MediaKind,
	label: string,
) => ReactNode | null {
	const hold = useContext(HoldExternalMediaContext);
	const assets = useAssetUrls();
	return useCallback(
		(url, kind, label) => {
			if (!hold) return null;
			const u = URL.canParse(url, window.location.href)
				? new URL(url, window.location.href)
				: null;
			if (u && /^https?:$/.test(u.protocol)) {
				if (u.origin !== window.location.origin)
					return <ExternalMedia kind={kind} label={label} url={u} />;
				const sha = /\/([0-9a-f]{64})$/.exec(u.pathname)?.[1];
				if (
					sha &&
					new URL(assets.blob(sha), window.location.href).href === u.href
				)
					return null;
			}
			return <MediaBlocked kind={kind} label={label} />;
		},
		[hold, assets],
	);
}
