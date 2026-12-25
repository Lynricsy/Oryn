import { fireEvent, render, screen } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { imageSrc } from "../lib/image-src";
import { Output, ResultImages } from "./parts";

const PNG = "iVBORw0KGgo=";
const SHA = "a".repeat(64);

describe("工具结果图片（H1 / W13）", () => {
	afterEach(() => vi.restoreAllMocks());

	it("只接受栅格图类型；SVG / HTML 等活动文档类型不生成地址", () => {
		expect(imageSrc(PNG, "image/png")).toBe(`data:image/png;base64,${PNG}`);
		expect(imageSrc(PNG, "IMAGE/JPEG; charset=x")).toBe(
			`data:image/jpeg;base64,${PNG}`,
		);
		expect(imageSrc(`blob:sha256:${SHA}`, "image/webp")).toBe(
			`/api/v1/blobs/${SHA}`,
		);
		for (const t of ["image/svg+xml", "text/html", "application/xhtml+xml", ""])
			expect(imageSrc(PNG, t)).toBeNull();
		expect(imageSrc(`blob:sha256:${SHA}`, "image/svg+xml")).toBeNull();
		// data 里夹带 URL 语法时拒绝
		expect(imageSrc('x";alert(1)//', "image/png")).toBeNull();
	});

	it("SVG 结果图清洗后作 data: 图片显示：脚本与外链都不在里面，也不会打开新窗口", () => {
		const open = vi.spyOn(window, "open").mockReturnValue(null);
		const svg =
			'<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 9 9"><script>alert(1)</script><circle r="4"/><text>中文</text></svg>';
		const data = btoa(String.fromCharCode(...new TextEncoder().encode(svg)));
		const { container } = render(
			<ResultImages
				result={{
					content: [{ type: "image", data, mimeType: "image/svg+xml" }],
				}}
			/>,
		);
		const src = decodeURIComponent(
			container.querySelector("img")?.getAttribute("src") ?? "",
		);
		expect(src).toMatch(/^data:image\/svg\+xml/);
		expect(src).toContain("circle");
		expect(src).toContain("中文");
		expect(src).not.toContain("script");
		expect(open).not.toHaveBeenCalled();
	});

	it("图片加载不出来时写明，可重试", () => {
		const { container } = render(
			<ResultImages
				result={{
					content: [{ type: "image", data: PNG, mimeType: "image/png" }],
				}}
			/>,
		);
		fireEvent.error(container.querySelector("img") as HTMLImageElement);
		expect(container.querySelector("img")).toBeNull();
		expect(container.textContent).toContain("图片没有加载出来");
		fireEvent.click(screen.getByRole("button", { name: "重试" }));
		expect(container.querySelector("img")).not.toBeNull();
	});

	it("点击 blob 引用的缩略图在应用内查看器里用 <img> 打开", () => {
		const open = vi.spyOn(window, "open").mockReturnValue(null);
		const create = vi.spyOn(URL, "createObjectURL");
		render(
			<ResultImages
				result={{
					content: [
						{
							type: "image",
							data: `blob:sha256:${SHA}`,
							mimeType: "image/png",
						},
					],
				}}
			/>,
		);
		fireEvent.click(screen.getByRole("button", { name: "打开图片 1" }));
		const dialog = screen.getByRole("dialog");
		const img = dialog.querySelector("img");
		expect(img?.getAttribute("src")).toBe(`/api/v1/blobs/${SHA}`);
		expect(open).not.toHaveBeenCalled();
		expect(create).not.toHaveBeenCalled();
	});
});

describe("工具渲染器界面文案走 i18n（W15）", () => {
	it("展开 / 收起按钮按当前语言显示并带行数", () => {
		const text = Array.from({ length: 20 }, (_, i) => `line ${i}`).join("\n");
		render(<Output text={text} maxLines={5} />);
		const btn = screen.getByRole("button", { name: "⋯ 还有 15 行" });
		fireEvent.click(btn);
		expect(screen.getByRole("button", { name: "收起" })).toBeInTheDocument();
	});
});

describe("长输出", () => {
	const lines = Array.from({ length: 200 }, (_, i) => `compiling unit ${i}`);
	const failing = [
		...lines,
		"error: undefined symbol FOO",
		"make: *** [all] Error 2",
	].join("\n");

	it("失败时不用点开就看得到开头与结尾的错误", () => {
		const { container } = render(<Output text={failing} maxLines={12} error />);
		expect(container.textContent).toContain("compiling unit 0");
		expect(container.textContent).toContain("make: *** [all] Error 2");
		expect(container.textContent).not.toContain("compiling unit 50");
		expect(screen.getByRole("button").textContent).toContain("187");
	});

	it("成功时仍从开头显示", () => {
		const { container } = render(<Output text={failing} maxLines={12} />);
		expect(container.textContent).toContain("compiling unit 11");
		expect(container.textContent).not.toContain("Error 2");
	});

	it("展开后在内部滚动（限高由 data-expanded 触发），收起按钮标明状态", () => {
		const { container } = render(<Output text={failing} maxLines={12} error />);
		fireEvent.click(screen.getByRole("button"));
		expect(container.querySelector(".tv-out[data-expanded]")).not.toBeNull();
		const toggle = screen.getByRole("button", { name: "收起" });
		expect(toggle).toHaveAttribute("aria-expanded", "true");
		fireEvent.click(toggle);
		expect(container.querySelector("[data-expanded]")).toBeNull();
	});
});
