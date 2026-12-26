/**
 * 写剪贴板并报告结果。普通 http 打开时浏览器不给 Clipboard API，改用旧的复制命令；两样都不行（权限被拒、用户激活已失效）时为 false。
 * 调用方据此区分「已复制」与「复制失败，需要手动复制」，不把发出请求当成成功。
 */
export async function copyToClipboard(text: string): Promise<boolean> {
	if (typeof navigator === "undefined") return false;
	if (!navigator.clipboard) return copyByCommand(text);
	try {
		await navigator.clipboard.writeText(text);
		return true;
	} catch {
		return false;
	}
}

/** 选中一个临时文本框再执行复制命令。放在当前焦点旁边：弹窗开着时，弹窗外面的元素选不中。 */
function copyByCommand(text: string): boolean {
	if (!document.execCommand) return false;
	const back = document.activeElement;
	const area = document.createElement("textarea");
	area.value = text;
	area.readOnly = true;
	area.setAttribute("aria-hidden", "true");
	area.style.cssText = "position:fixed;top:0;left:0;opacity:0;font-size:16px";
	(back?.parentElement ?? document.body).append(area);
	area.focus({ preventScroll: true });
	area.select();
	try {
		return document.execCommand("copy");
	} catch {
		return false;
	} finally {
		area.remove();
		if (back instanceof HTMLElement) back.focus({ preventScroll: true });
	}
}
