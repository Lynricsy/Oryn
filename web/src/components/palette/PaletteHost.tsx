/**
 * 命令面板的挂载点（主包里）：只在打开时按需加载面板分块；分块加载期间不画任何东西，加载完即出现。
 * 挂着期间登记自己（`claimPalette`），上下文菜单据此决定有没有「搜索」。文件模式（快速打开）是另一个面板，外壳相同。
 */
import { lazy, type ReactNode, Suspense, useEffect } from "react";
import { useLocation } from "react-router";
import {
	claimPalette,
	closePalette,
	usePaletteFilesOf,
	usePaletteOpen,
} from "./palette-state";

const CommandPalette = lazy(() =>
	import("./CommandPalette").then((m) => ({ default: m.CommandPalette })),
);

const FilePalette = lazy(() =>
	import("./FilePalette").then((m) => ({ default: m.FilePalette })),
);

export function PaletteHost(): ReactNode {
	useEffect(claimPalette, []);
	const filesOf = usePaletteFilesOf();
	const { pathname } = useLocation();
	// 开着面板换了页（提示里的「打开」、通知）：不盖在新页面上，也不把焦点从新页面抢回来
	useEffect(() => {
		if (pathname) return () => closePalette(false);
	}, [pathname]);
	if (!usePaletteOpen()) return null;
	return (
		<Suspense fallback={null}>
			{filesOf ? (
				<FilePalette key={filesOf} threadId={filesOf} />
			) : (
				<CommandPalette />
			)}
		</Suspense>
	);
}
