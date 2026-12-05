/**
 * 转录 Markdown 里的事项链接（M49）：`[#12 标题](/items/12)` 站内打开（不新开窗口）——主线页里只改 `?item=12`，别处到
 * `/items/12`；仓库文档（`relativeTo`）里的 `/items/…` 是仓库路径，不算事项。
 */
import { render, screen } from "@testing-library/react";
import { MemoryRouter } from "react-router";
import { describe, expect, it } from "vitest";
import { Markdown } from "../markdown/Markdown";
import { parseItemHref, WorkItemHost } from "./item-link";

const TEXT = "记成事项 [#12 发布 v2.3](/items/12) 了";

function mount(host: boolean, relative = false) {
	const md = (
		<Markdown
			text={TEXT}
			{...(relative
				? {
						relativeTo: { link: (h: string) => `/repo${h}`, image: () => null },
					}
				: {})}
		/>
	);
	return render(
		<MemoryRouter initialEntries={["/assistant/b/bot_primary"]}>
			{host ? <WorkItemHost>{md}</WorkItemHost> : md}
		</MemoryRouter>,
	);
}

describe("事项链接", () => {
	it("parseItemHref 只认 /items/<正整数>（可带同源前缀）", () => {
		expect(parseItemHref("/items/12")).toBe(12);
		expect(parseItemHref(`${location.origin}/items/7`)).toBe(7);
		expect(parseItemHref("/items/0")).toBeNull();
		expect(parseItemHref("/items/12/x")).toBeNull();
		expect(parseItemHref("https://evil.example/items/12")).toBeNull();
	});

	it("主线页里改 ?item=，别处到 /items/N，都不新开窗口", async () => {
		const a = mount(true);
		const link = await screen.findByRole("link", { name: "#12 发布 v2.3" });
		expect(link).toHaveAttribute("href", "/assistant/b/bot_primary?item=12");
		expect(link).not.toHaveAttribute("target");
		a.unmount();
		mount(false);
		expect(
			await screen.findByRole("link", { name: "#12 发布 v2.3" }),
		).toHaveAttribute("href", "/items/12");
	});

	it("仓库文档里的 /items/… 按仓库路径解析", async () => {
		mount(true, true);
		expect(
			await screen.findByRole("link", { name: "#12 发布 v2.3" }),
		).toHaveAttribute("href", "/repo/items/12");
	});
});
