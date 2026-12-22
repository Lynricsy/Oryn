import { afterEach, describe, expect, it } from "vitest";
import source from "../../public/theme-init.js?raw";

/** `public/theme-init.js` 是首帧前的经典脚本，这里直接执行它的源码，检查只靠它写出的 `<html>` 属性。 */
const runInit = () => new Function(source)();

describe("theme-init.js 首帧属性", () => {
	afterEach(() => {
		localStorage.clear();
		const root = document.documentElement;
		delete root.dataset.theme;
		delete root.dataset.accent;
		delete root.dataset.wallpaper;
		delete root.dataset.motion;
		delete root.dataset.transparency;
		root.removeAttribute("style");
	});

	it.each(["aurora", "waves", "grain"])(
		"显式深色 + %s 壁纸时首帧就是深色",
		(wallpaper) => {
			localStorage.setItem(
				"oryn.theme",
				JSON.stringify({ mode: "dark", accent: "fox", wallpaper }),
			);
			runInit();
			expect(document.documentElement.dataset).toMatchObject({
				theme: "dark",
				accent: "fox",
				wallpaper,
			});
		},
	);

	it("显示偏好在首帧就位；存储损坏时按系统默认", () => {
		localStorage.setItem(
			"oryn.theme",
			JSON.stringify({
				motion: "reduce",
				transparency: "reduce",
				textScale: "l",
				convWidth: "wide",
			}),
		);
		runInit();
		const root = document.documentElement;
		expect(root.dataset).toMatchObject({
			motion: "reduce",
			transparency: "reduce",
		});
		expect(root.style.getPropertyValue("--text-scale")).toBe("1.125");
		expect(root.style.getPropertyValue("--conv-max-w")).toBe("64rem");
		localStorage.setItem("oryn.theme", "{oops");
		runInit();
		expect(root.dataset).toMatchObject({
			motion: "full",
			transparency: "full",
		});
	});

	it("选了自定义壁纸但本机没有图片时留在极光，明暗不受影响", () => {
		localStorage.setItem(
			"oryn.theme",
			JSON.stringify({ mode: "dark", wallpaper: "custom" }),
		);
		runInit();
		expect(document.documentElement.dataset).toMatchObject({
			theme: "dark",
			wallpaper: "aurora",
		});
	});
});
