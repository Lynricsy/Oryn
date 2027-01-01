/**
 * `$$IMG<n>$$`、`$$VID<n>$$`、`$$ATT<n>$$`、`$$MDL<n>$$`、`$$SEC<n>$$`（M51）：agent 回指主人发来的原子。
 * 按本线程转录里该消息之前的用户消息 `richText` 对号（`atoms.ts`），药丸与用户气泡里的原子同款（`ui/TokenPill`，
 * 复制得到原文令牌）：
 * - IMG：独占一段时内嵌原图（用户消息里的图片块，经 `imageSrc`；进正文灯箱）；句中是药丸，悬停显示缩略图，点开看大图。
 * - VID：独占一段且知道原路径时活读内嵌播放（同 `EmbedMedia`）；否则药丸。
 * - ATT / MDL / SEC：药丸。密钥只显示名字（命名密钥的 id）或 `#n`，值从不在转录里。
 * 找不到（更早的消息没加载、编号不对）时原样显示文字令牌，不当公式。
 */
import type { ReactNode } from "react";
import { useTranslation } from "react-i18next";
import { useAssetUrls } from "../../lib/asset-urls";
import { fileGlyph, GLYPH, modelGlyph } from "../../lib/composer-glyphs";
import { mediaOf } from "../../lib/embed-target";
import { imageSrc } from "../../lib/image-src";
import { modelLabel } from "../../lib/user-tokens";
import { viewPictures } from "../../state/viewing-pictures";
import { TokenPill } from "../ui/TokenPill";
import type { AtomEntry } from "./atoms";
import { EmbedMedia } from "./EmbedMedia";
import type { EmbedEnv } from "./env";

const str = (v: unknown): string => (typeof v === "string" ? v : "");

export function AtomRef({
	env,
	name,
	solo,
	live,
	eager = false,
}: {
	env: EmbedEnv;
	/** 令牌名（`IMG1`） */
	name: string;
	solo: boolean;
	live: boolean;
	/** 图片在屏幕外也马上载入 */
	eager?: boolean | undefined;
}): ReactNode {
	const raw = `$$${name}$$`;
	const entry = env.atoms.get(name);
	if (!entry)
		return (
			<span className="md-atom-raw" data-atom-missing="">
				{raw}
			</span>
		);
	switch (entry.kind) {
		case "IMG":
			return (
				<ImageAtom
					env={env}
					entry={entry}
					raw={raw}
					solo={solo && !live}
					eager={eager}
				/>
			);
		case "VID": {
			const media = entry.link ? mediaOf(entry.link) : null;
			if (
				solo &&
				!live &&
				entry.link &&
				media?.kind === "video" &&
				!env.readOnly &&
				!env.libraryOnly
			)
				return (
					<EmbedMedia
						env={env}
						target={entry.link}
						source={{ kind: "local", paths: [entry.link] }}
						media={media}
						alt=""
						solo
						live={false}
					/>
				);
			return (
				<TokenPill
					token="video"
					kind="image"
					glyph={fileGlyph("v.mp4")}
					label={`#${entry.n}`}
					title={entry.link}
					raw={raw}
				/>
			);
		}
		case "ATT":
			return (
				<TokenPill
					token="attachment"
					kind="paste"
					glyph={GLYPH.paste}
					label={`#${entry.n}`}
					raw={raw}
				/>
			);
		case "MDL": {
			const selector = str(entry.atom.selector);
			return (
				<TokenPill
					token="model"
					kind="mention"
					category="models"
					glyph={modelGlyph(selector)}
					label={
						selector
							? modelLabel(selector, str(entry.atom.name) || undefined)
							: `#${entry.n}`
					}
					title={selector || undefined}
					raw={raw}
				/>
			);
		}
		case "SEC":
			return <SecretAtom entry={entry} raw={raw} />;
	}
}

function SecretAtom({
	entry,
	raw,
}: {
	entry: AtomEntry;
	raw: string;
}): ReactNode {
	const { t } = useTranslation();
	const id = str(entry.atom.id);
	return (
		<TokenPill
			token="secret"
			kind="secret"
			glyph={GLYPH.secret}
			label={entry.atom.ephemeral === true || !id ? `#${entry.n}` : id}
			title={t("transcript.chip.secretTitle")}
			raw={raw}
		/>
	);
}

function ImageAtom({
	env,
	entry,
	raw,
	solo,
	eager,
}: {
	env: EmbedEnv;
	entry: AtomEntry;
	raw: string;
	solo: boolean;
	eager: boolean;
}): ReactNode {
	const { t } = useTranslation();
	const assets = useAssetUrls();
	const src = entry.image
		? imageSrc(entry.image.data, entry.image.mimeType, assets.blob)
		: null;
	const alt = t("image.alt", { n: entry.n });
	if (solo && src)
		return (
			<span className="md-embed md-embed-block" data-embed-media="image">
				<img src={src} alt={alt} loading={eager ? "eager" : "lazy"} />
			</span>
		);
	const media = entry.link ? mediaOf(entry.link) : null;
	if (solo && entry.link && media?.kind === "image" && !env.readOnly)
		return (
			<EmbedMedia
				env={env}
				target={entry.link}
				source={{ kind: "local", paths: [entry.link] }}
				media={media}
				alt={alt}
				solo
				live={false}
				eager={eager}
			/>
		);
	const pill = (
		<TokenPill
			token="image"
			kind="image"
			glyph={GLYPH.image}
			label={`#${entry.n}`}
			title={src ? undefined : entry.link}
			raw={raw}
		/>
	);
	if (!src) return pill;
	return (
		<button
			type="button"
			className="md-atom-img"
			aria-label={t("image.open", { n: entry.n })}
			// 灯箱挂在根上：在提问卡里点开时，Esc 与数字键才不会连卡片一起动
			onClick={() =>
				viewPictures({
					images: [{ src, alt }],
					index: 0,
					threadId: env.threadId,
				})
			}
		>
			{pill}
			<span className="md-atom-thumb" aria-hidden>
				<img src={src} alt="" loading="lazy" />
			</span>
		</button>
	);
}
