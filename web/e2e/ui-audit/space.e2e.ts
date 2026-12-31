/** 空间分区：Space 页（聊天、进度、定时、线程卡片）与它的菜单、对话框。 */
import type { Page, TestInfo } from "@playwright/test";
import { isMobile, lastOverlay, settle, surface } from "./audit";

const SPACE = `/space/spc_01JD0000000000000000SPC001`;
const READY = "[data-testid=transcript]";

/** 手机上侧栏是另一页（已经切过去就不再点：重开时标签栏可能正被关闭中的抽屉盖着）。 */
async function side(page: Page, info: TestInfo) {
	if (!isMobile(info)) return;
	const progress = page.locator("[data-testid=space-progress]");
	if (!(await progress.isVisible())) {
		await page
			.locator("[data-space-tab=threads]")
			.filter({ visible: true })
			.first()
			.click();
		await progress.waitFor();
	}
	await settle(page);
}

/** Space 操作菜单：宽页头点「空间操作」，手机点标题胶囊。 */
async function openMenu(page: Page, info: TestInfo) {
	if (isMobile(info)) {
		await page
			.getByTestId("space-title")
			.filter({ visible: true })
			.first()
			.click();
		return page.getByTestId("title-menu");
	}
	await page.getByRole("button", { name: "空间操作" }).click();
	// 页面里常驻的「协调者的提问」也是 role=dialog，且排在菜单后面，不能取最后一个浮层
	return page.getByRole("menu").filter({ visible: true });
}

surface({ id: "space.page", path: SPACE, ready: READY });
surface({
	id: "space.side",
	path: SPACE,
	ready: READY,
	open: async (page, info) => {
		await side(page, info);
		return undefined;
	},
});
surface({
	id: "space.menu",
	path: SPACE,
	ready: READY,
	open: openMenu,
});
surface({
	id: "space.edit-dialog",
	path: SPACE,
	ready: READY,
	open: async (page, info) => {
		const menu = await openMenu(page, info);
		// 基线手机上这份菜单一直在挪动（Playwright 判为 not stable，强制点也落空），直接派发 click；after 上菜单进顶层后稳定
		await menu
			.getByText(isMobile(info) ? "编辑" : "编辑空间", { exact: true })
			.dispatchEvent("click");
		return page.getByRole("dialog", { name: "编辑空间" });
	},
	noReopen: true,
});
surface({
	id: "space.thread-menu",
	path: SPACE,
	ready: READY,
	open: async (page, info) => {
		await side(page, info);
		await page.getByRole("button", { name: "线程操作" }).first().focus();
		await page.keyboard.press("Enter");
		return lastOverlay(page);
	},
	noReopen: true,
});
surface({
	id: "space.add-thread",
	path: SPACE,
	ready: READY,
	open: async (page, info) => {
		await side(page, info);
		await page.getByRole("button", { name: "加入线程" }).click();
		await settle(page);
		return undefined;
	},
});
surface({
	id: "space.schedule-dialog",
	path: SPACE,
	ready: READY,
	open: async (page, info) => {
		await side(page, info);
		await page.locator("[data-rail-tab=schedule]").click();
		await page
			.getByRole("button", { name: /的操作$/ })
			.first()
			.click();
		await page.getByRole("menuitem", { name: "编辑" }).click();
		const dialog = page.getByRole("dialog", { name: "编辑定时" });
		await dialog.getByRole("textbox").first().waitFor();
		await settle(page);
		return dialog;
	},
});
surface({
	id: "space.schedule-menu",
	path: SPACE,
	ready: READY,
	open: async (page, info) => {
		await side(page, info);
		await page.locator("[data-rail-tab=schedule]").click();
		await page
			.getByRole("button", { name: /的操作$/ })
			.first()
			.click();
		return lastOverlay(page);
	},
});
