/**
 * 主人点的刷新：会打断手头的事就先问一句，不会就直接刷新，回来还在原处（`reload-place.ts`）。
 */
import type { TFunction } from "i18next";
import { confirmAction } from "./confirm";
import { agreeToUnload, losesUnsaved, losesUpload } from "./leave-page";
import { savePlace } from "./reload-place";

const driving = new Set<() => boolean>();

/** 登记「主人正在这一页里操作桌面」。返回注销函数。 */
export function holdsDesktop(drives: () => boolean): () => void {
	driving.add(drives);
	return () => driving.delete(drives);
}

type Break = "unsaved" | "upload" | "desktop";

/** 刷新会打断的事，同时有几样就都列出来：同意之后浏览器不再问，漏说的会不声不响地丢掉。 */
function reloadBreaks(): Break[] {
	const breaks: Break[] = [];
	if (losesUnsaved()) breaks.push("unsaved");
	if (losesUpload()) breaks.push("upload");
	if ([...driving].some((drives) => drives())) breaks.push("desktop");
	return breaks;
}

export async function reloadPage(t: TFunction): Promise<void> {
	const breaks = reloadBreaks();
	if (
		breaks.length > 0 &&
		!(await confirmAction({
			title: t("newVersion.ask"),
			body: breaks.map((what) => t(`newVersion.breaks.${what}`)).join("\n"),
			action: t("newVersion.reload"),
		}))
	)
		return;
	savePlace();
	agreeToUnload();
	window.location.reload();
}
