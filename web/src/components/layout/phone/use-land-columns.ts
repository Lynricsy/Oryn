import { useEffect, useRef } from "react";
import { uiStore, useUi } from "../../../state/ui";

/**
 * 手机横过来：宽度只够左侧栏和右侧栏留一个，两个都开着对话就剩一条缝。后打开的那个留下，另一个收起。
 * 刚横过来时两个都记着开，留右侧栏（它是这段对话自己的）。
 */
export function useLandColumns(
	land: boolean,
	pathname: string,
	shown: boolean,
): void {
	const page = /^\/space\//.test(pathname)
		? "space"
		: /^\/assistant(\/|$)/.test(pathname)
			? "bot"
			: /^\/t\//.test(pathname)
				? "thread"
				: null;
	const right = useUi((s) => {
		if (!land) return false;
		if (page === "space") return s.spaceSideOpen;
		if (page === "bot") return s.botSideOpen;
		if (page === "thread")
			return s.panelOpen || s.filePreview !== null || s.beside !== null;
		return false;
	});
	const was = useRef({ shown: false, right: false });
	useEffect(() => {
		const before = was.current;
		was.current = { shown: land && shown, right };
		if (!land || !shown || !right) return;
		const ui = uiStore.getState();
		// 预览里有没保存的改动：不替他关
		const dirty =
			page === "thread" &&
			ui.filePreview !== null &&
			ui.fileDirty[ui.filePreview.threadId];
		if (before.shown || !before.right || dirty) {
			ui.setSidebarCollapsed(true);
			ui.setSidebar(false);
			return;
		}
		if (page === "space") ui.setSpaceSide(false);
		else if (page === "bot") ui.setBotSide(false);
		else {
			ui.setPanel(false);
			ui.closeBeside();
			ui.previewFile(null);
		}
	}, [land, shown, right, page]);
}
