/** 图形表和文件名映射只在出现文件时下载。固定尺寸的通用图标不影响正文和虚拟列表测量。 */
import { lazy, memo, type ReactNode, Suspense } from "react";
import type { FileTypeIconProps } from "./FileTypeGlyph";

export type { FileTypeIconProps };

function GenericFile({
	name,
	kind,
	open: _open,
	mime: _mime,
	iconKey: _key,
	size = 16,
	className,
	...rest
}: FileTypeIconProps): ReactNode {
	const folder = kind === "dir" || (!kind && name.endsWith("/"));
	return (
		// biome-ignore lint/a11y/noSvgWithoutTitle: 与彩色图标共用无障碍名称
		<svg
			viewBox="0 0 16 16"
			width={size}
			height={size}
			fill="none"
			stroke="currentColor"
			aria-hidden={rest["aria-label"] ? undefined : true}
			focusable="false"
			className={className ? `shrink-0 ${className}` : "shrink-0"}
			{...rest}
		>
			<path d={folder ? "M1 3h5l2 2h7v8H1Z" : "M3 1h6l4 4v10H3ZM9 1v4h4"} />
		</svg>
	);
}

const Glyph = lazy(() =>
	import("./FileTypeGlyph").catch(() => ({ default: GenericFile })),
);

export const FileTypeIcon = memo(function FileTypeIcon(
	props: FileTypeIconProps,
): ReactNode {
	return (
		<Suspense fallback={<GenericFile {...props} />}>
			<Glyph {...props} />
		</Suspense>
	);
});
