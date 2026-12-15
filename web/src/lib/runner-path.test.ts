/** runner 上的目录路径：线上形式的规整（POSIX 与 Windows 盘符 / UNC）与基名。 */
import { describe, expect, it } from "vitest";
import { normalizeRunnerPath, runnerBaseName } from "./runner-path";

describe("normalizeRunnerPath", () => {
	it.each([
		["windows", "c:\\a\\b\\", "c:/a/b"],
		["windows", " D:\\proj ", "D:/proj"],
		["windows", "C:\\", "C:/"],
		["windows", "\\\\srv\\share\\d", "//srv/share/d"],
		["linux", "/home/a/code/", "/home/a/code"],
		["linux", "/", "/"],
		["darwin", "/Users/a/Documents/proj", "/Users/a/Documents/proj"],
	])("%s：%j → %j", (os, input, want) => {
		expect(normalizeRunnerPath(os, input)).toBe(want);
	});

	it.each([
		["linux", "a/b"],
		["linux", "C:/x"],
		["linux", ""],
		["windows", "/home/a"],
		["windows", "C:rel"],
		["windows", "//"],
		[undefined, "~/code"],
	])("%s：%j 不是绝对路径", (os, input) => {
		expect(normalizeRunnerPath(os, input)).toBeNull();
	});
});

describe("runnerBaseName", () => {
	it("取最后一段；根目录原样返回", () => {
		expect(runnerBaseName("C:/Users/a/proj")).toBe("proj");
		expect(runnerBaseName("/home/a/code")).toBe("code");
		expect(runnerBaseName("//srv/share/d")).toBe("d");
		expect(runnerBaseName("C:/")).toBe("C:/");
		expect(runnerBaseName("/")).toBe("/");
	});
});
