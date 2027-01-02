/** 弹窗里操作失败：报错写在正文里，按钮在底栏。报错不在眼前就把正文滚过去，不然像是点了没反应。 */
import { type RefObject, useEffect } from "react";

/** 离正文上下边至少留这么多；底栏上沿有一段渐隐 */
const PAD = 16;

function reveal(body: HTMLElement, alert: Element): void {
	const view = body.getBoundingClientRect();
	const box = alert.getBoundingClientRect();
	const above = box.top - view.top - PAD;
	const below = box.bottom - view.bottom + PAD;
	// 比正文还高时先露开头
	if (above < 0) body.scrollTop += above;
	else if (below > 0) body.scrollTop += Math.min(below, above);
}

/** 只管按过按钮或提交之后新出来的：打开时就有的提示不动正文。 */
export function useRevealAlert(
	dialogRef: RefObject<HTMLElement | null>,
	bodyRef: RefObject<HTMLElement | null>,
	open: boolean,
): void {
	useEffect(() => {
		const dialog = dialogRef.current;
		const body = bodyRef.current;
		if (!open || !dialog || !body) return;
		let acted = false;
		const act = () => {
			acted = true;
		};
		const seen = new MutationObserver((records) => {
			if (!acted) return;
			for (const { addedNodes } of records)
				for (const node of addedNodes) {
					if (!(node instanceof Element)) continue;
					const alert = node.matches("[role=alert]")
						? node
						: node.querySelector("[role=alert]");
					if (!alert) continue;
					acted = false;
					reveal(body, alert);
					return;
				}
		});
		dialog.addEventListener("click", act, true);
		dialog.addEventListener("submit", act, true);
		seen.observe(body, { childList: true, subtree: true });
		return () => {
			seen.disconnect();
			dialog.removeEventListener("click", act, true);
			dialog.removeEventListener("submit", act, true);
		};
	}, [dialogRef, bodyRef, open]);
}
