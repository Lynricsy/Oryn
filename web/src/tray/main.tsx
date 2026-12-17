// 托盘面板入口（Windows / macOS 右键托盘图标弹出的本地页，壳 traypanel.rs）。与连接页一样不打包思源黑体分片
import "@fontsource-variable/fraunces/opsz.css";
import "@fontsource-variable/jetbrains-mono/index.css";
import "@fontsource-variable/mona-sans/index.css";
import { StrictMode } from "react";
import { createRoot } from "react-dom/client";
import { ensureInitialLocale } from "../i18n";
import { installTheme } from "../state/theme";
import { TrayPanel } from "./TrayPanel";

async function boot() {
	const root = document.getElementById("root");
	if (!root) throw new Error("缺少 #root 挂载点");
	installTheme();
	await ensureInitialLocale();
	createRoot(root).render(
		<StrictMode>
			<TrayPanel />
		</StrictMode>,
	);
}

void boot();
