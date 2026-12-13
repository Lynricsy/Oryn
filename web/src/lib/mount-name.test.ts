/** 挂载名规则与服务端 `internal/links/mountname` 一致：添加关联对话框按它预览缺省名。 */
import { describe, expect, it } from "vitest";
import { defaultMountName, uniqueMountName } from "./mount-name";

describe("挂载名", () => {
	it("缺省名取仓库地址最后一段，托管项目或没有地址时取项目名", () => {
		expect(
			defaultMountName({
				name: "x",
				repoUrl: "git@github.com:Lynricsy/Oryn-Core.git",
			}),
		).toBe("oryn-core");
		expect(
			defaultMountName({ name: "x", repoUrl: "https://e.com/a/.dot repo/" }),
		).toBe("dot-repo");
		expect(defaultMountName({ name: "我的 笔记", hosted: true })).toBe("repo");
		expect(defaultMountName({ name: "  Notes", hosted: true })).toBe("notes");
	});

	it("与已有名或其环境变量名冲突时加后缀，总长不超过 40", () => {
		expect(uniqueMountName("oryn-core", ["oryn_core"])).toBe("oryn-core-2");
		expect(uniqueMountName("a", ["a", "a-2"])).toBe("a-3");
		const long = "x".repeat(40);
		expect(uniqueMountName(long, [long])).toBe(`${"x".repeat(38)}-2`);
	});
});
