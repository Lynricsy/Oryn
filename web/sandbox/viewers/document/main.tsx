// 文档查看器的入口（构建成 dist/sandbox/viewers/document.{js,css}）：读页面里的配置，挂到 #root。
// 正文样式与应用共用令牌（styles/tokens.css 按 `<html data-theme>` 取明暗）：这里按系统明暗写 data-theme，
// 切换时派发 THEME_EVENT 让 mermaid 图重画。

import { type ReactNode, useMemo } from "react";
import { createRoot } from "react-dom/client";
import { followSystemReduce } from "../../../src/lib/motion";
import { THEME_EVENT } from "../../../src/lib/theme-event";
import { useViewerBridge } from "../shared/bridge";
import {
	pickLocale,
	readViewerConfig,
	type ViewerConfig,
	type ViewMode,
	viewModeOf,
} from "../shared/config";
import { useViewerContent } from "../shared/content";
import { type ViewerStrings, viewerStrings } from "../shared/strings";
import { DocumentViewer } from "./DocumentViewer";
import { documentAssets } from "./ViewerMarkdown";
import "../../../src/styles/tokens.css";
import "../../../src/components/markdown/markdown.css";
import "../shared/shared.css";
import "./document.css";

const dark = window.matchMedia("(prefers-color-scheme: dark)");
function applyScheme(): void {
	document.documentElement.dataset.theme = dark.matches ? "dark" : "light";
	window.dispatchEvent(new Event(THEME_EVENT));
}
applyScheme();
followSystemReduce();
dark.addEventListener("change", applyScheme);

function App({
	config,
	view,
	strings,
}: {
	config: ViewerConfig;
	view: ViewMode;
	strings: ViewerStrings;
}): ReactNode {
	const content = useViewerContent(config, view);
	const comments = useViewerBridge();
	const assets = useMemo(
		() => documentAssets(config.root, window.location.href),
		[config.root],
	);
	return (
		<DocumentViewer
			content={content}
			view={view}
			strings={strings}
			assets={assets}
			comments={comments}
		/>
	);
}

const config = readViewerConfig(document);
const strings = viewerStrings(pickLocale(config?.locale));
const root = document.getElementById("root");
if (root)
	createRoot(root).render(
		config ? (
			<App
				config={config}
				view={viewModeOf(location.search)}
				strings={strings}
			/>
		) : (
			<p className="oryn-placeholder">{strings.loadFailed}</p>
		),
	);
