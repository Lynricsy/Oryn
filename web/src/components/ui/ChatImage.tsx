/**
 * 对话里的图片：加载失败时在原位写明「图片没有加载出来」，可以重试、打开原图，不留浏览器的破图标。
 * `onOpen` 给出时图片是按钮（点开看图器）；不给时是普通 `<img>`（正文里由 `Markdown` 统一接管点击）。
 */
import { type ComponentProps, type ReactNode, useState } from "react";
import { useTranslation } from "react-i18next";

const ACTION =
	"shrink-0 rounded text-accent-ink not-italic hover:underline focus-visible:outline-2 focus-visible:outline-[var(--ring)]";

export interface ChatImageProps
	extends Omit<ComponentProps<"img">, "src" | "alt" | "onError"> {
	/** null = 取不到；undefined = 还在取（SVG 要先取回文本，见 `lib/svg-image.ts`） */
	src: string | null | undefined;
	alt: string;
	onOpen?(): void;
	/** 按钮的读屏名字 */
	openLabel?: string;
	openClassName?: string;
}

export function ChatImage({
	src,
	alt,
	onOpen,
	openLabel,
	openClassName = "",
	...img
}: ChatImageProps): ReactNode {
	const { t } = useTranslation();
	const [failed, setFailed] = useState<{ src: string; linked: boolean }>();
	if (src === undefined)
		return (
			<span
				role="status"
				aria-label={t("image.loading")}
				className="inline-block h-16 w-24 rounded-md border border-border bg-inset"
			/>
		);
	const broken = src !== null && failed?.src === src;
	if (src === null || broken)
		return (
			<span
				data-image-failed=""
				className="inline-flex max-w-full flex-wrap items-center gap-x-2 rounded-md border border-border bg-inset px-2 py-1 text-muted text-xs"
			>
				<span className="min-w-0 break-words">
					{alt ? t("image.failedNamed", { name: alt }) : t("image.failed")}
				</span>
				{/* 链接里的图片（徽章）：外层链接本来就能点，不再套按钮 */}
				{broken && !failed.linked && (
					<button
						type="button"
						className={ACTION}
						onClick={() => setFailed(undefined)}
					>
						{t("image.retry")}
					</button>
				)}
				{broken && !failed.linked && /^https?:/i.test(src) && (
					<a
						href={src}
						target="_blank"
						rel="noopener noreferrer"
						className={ACTION}
					>
						{t("image.openOriginal")}
					</a>
				)}
			</span>
		);
	const picture = (
		<img
			loading="lazy"
			referrerPolicy="no-referrer"
			{...img}
			src={src}
			alt={alt}
			onError={(e) =>
				setFailed({
					src,
					linked: !onOpen && e.currentTarget.closest("a") !== null,
				})
			}
		/>
	);
	if (!onOpen) return picture;
	return (
		<button
			type="button"
			className={`inline-flex max-w-full cursor-zoom-in rounded-md focus-visible:outline-2 focus-visible:outline-[var(--ring)] focus-visible:outline-offset-2 ${openClassName}`}
			data-ctx-touch=""
			onClick={onOpen}
			aria-label={openLabel}
		>
			{picture}
		</button>
	);
}
