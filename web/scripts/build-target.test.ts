// @vitest-environment node
/** 每个构建入口的目标都是写死的那一组：升级 Vite 或漏写一处，缺省值就会悄悄抬高最低系统版本。 */
import { resolveConfig } from "vite";
import { describe, expect, it } from "vitest";
import { BUILD_TARGET } from "../vite.target.ts";

const builds: [config: string, mode: string][] = [
	["vite.config.ts", "production"],
	["vite.config.ts", "launcher"],
	["vite.sandbox.config.ts", "production"],
	["vite.sandbox.config.ts", "viewer-pdf"],
];

describe("构建目标", () => {
	it("Safari 与 iOS 是 16.4", () => {
		expect(BUILD_TARGET).toEqual(
			expect.arrayContaining(["safari16.4", "ios16.4"]),
		);
	});

	it.each(builds)("%s --mode %s 的脚本与样式都用它", async (file, mode) => {
		const { build } = await resolveConfig(
			{ configFile: file, logLevel: "silent" },
			"build",
			mode,
		);
		expect(build.target).toEqual(BUILD_TARGET);
		expect(build.cssTarget).toEqual(BUILD_TARGET);
	});
});
