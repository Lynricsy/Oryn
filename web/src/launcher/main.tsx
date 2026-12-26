// 连接页入口（桌面壳内置的唯一页面，M6 计划 4）。中文不打包思源黑体分片（用系统字体），避免把十几 MB 字体打进安装包
import "@fontsource-variable/fraunces/opsz.css";
import "@fontsource-variable/jetbrains-mono/index.css";
import "@fontsource-variable/mona-sans/index.css";
import { StrictMode } from "react";
import { createRoot } from "react-dom/client";
import { WindowControls } from "../components/layout/WindowControls";
import { ensureInitialLocale } from "../i18n";
import { installNoFocusZoom } from "../lib/viewport";
import { installTheme } from "../state/theme";
import { Launcher } from "./Launcher";

async function boot() {
	const root = document.getElementById("root");
	if (!root) throw new Error("缺少 #root 挂载点");
	installTheme();
	// iOS 移动壳的连接页也有地址输入框：聚焦时不自动放大整页
	installNoFocusZoom();
	await ensureInitialLocale();
	createRoot(root).render(
		<StrictMode>
			<Launcher />
			<WindowControls />
		</StrictMode>,
	);
}

void boot();
