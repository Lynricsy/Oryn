/**
 * 主人点的刷新：会打断手头的事就先问一句，不会就直接刷新，回来还在原处（`reload-place.ts`）。
 */
import type { TFunction } from "i18next";
import { uploading } from "../state/live-attachments";
import { confirmAction } from "./confirm";
import { losesOnUnload } from "./leave-page";
import { savePlace } from "./reload-place";

const driving = new Set<() => boolean>();

/** 登记「主人正在这一页里操作桌面」。返回注销函数。 */
export function holdsDesktop(drives: () => boolean): () => void {
	driving.add(drives);
	return () => driving.delete(drives);
}

/** 刷新会打断什么；先说丢了找不回来的。 */
export function reloadBreaks(): "upload" | "unsaved" | "desktop" | null {
	if (uploading()) return "upload";
	if (losesOnUnload()) return "unsaved";
	return [...driving].some((drives) => drives()) ? "desktop" : null;
}

export async function reloadPage(t: TFunction): Promise<void> {
	const breaks = reloadBreaks();
	if (
		breaks &&
		!(await confirmAction({
			title: t("newVersion.ask"),
			body: t(`newVersion.breaks.${breaks}`),
			action: t("newVersion.reload"),
		}))
	)
		return;
	savePlace();
	// 已经问过了，各处登记的「离开前询问」不再问第二遍
	const quiet = (e: Event) => e.stopImmediatePropagation();
	window.addEventListener("beforeunload", quiet, true);
	window.location.reload();
}
