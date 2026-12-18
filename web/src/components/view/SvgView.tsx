/** 视图的 `svg` 块：经 `sanitizeSvgMarkup` 清洗后内联，容器桥接 omp 的 SVG 主题变量。 */
import { type ReactNode, useEffect, useMemo, useRef } from "react";
import { useTranslation } from "react-i18next";
import { sanitizeSvgMarkup } from "../../lib/ask-form";
import { SVG_THEME_VARS } from "../../lib/svg-theme";
import type { SvgBlock } from "../../lib/view/spec";

export function SvgView({
	block,
	streaming,
}: {
	block: SvgBlock;
	streaming: boolean;
}): ReactNode {
	const { t } = useTranslation();
	const hostRef = useRef<HTMLDivElement>(null);
	// 流式中的标记还不完整：不清洗、不挂载
	const clean = useMemo(
		() => (streaming ? null : sanitizeSvgMarkup(block.svg)),
		[streaming, block.svg],
	);
	useEffect(() => {
		if (hostRef.current) hostRef.current.innerHTML = clean ?? "";
	}, [clean]);

	if (streaming) return <div aria-hidden className="view-tray h-40 w-full" />;
	if (!clean)
		return (
			<p className="view-tray m-0 px-3.5 py-2.5 text-faint text-xs">
				{t("view.block.svgInvalid")}
			</p>
		);
	// 插图收进托盘；SVG 里的 --surface 仍是瓷面色，画出来的方块浮在托盘上
	return (
		<figure
			className="m-0 flex min-w-0 flex-col gap-1.5"
			style={SVG_THEME_VARS}
		>
			<div
				ref={hostRef}
				role="img"
				aria-label={block.caption ?? t("view.block.svg")}
				className="view-tray flex justify-center overflow-auto px-3.5 py-3 text-fg [&_svg]:block [&_svg]:h-auto [&_svg]:max-w-full"
			/>
			{block.caption && (
				<figcaption className="text-center text-[0.71875rem] text-faint">
					{block.caption}
				</figcaption>
			)}
		</figure>
	);
}
