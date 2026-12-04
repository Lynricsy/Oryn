import { beforeAll, describe, expect, it } from "vitest";
import en from "../i18n/locales/en.json";
import zh from "../i18n/locales/zh-CN.json";
import { SWAP_FAIL_CODES } from "./orb-swap";
import { RESTORE_FAIL_CODES, restoreFailLabel } from "./workspace-archive";

// 前端 tsconfig 不带 Node 类型（静态导入 node:fs 过不了 tsc），只声明用到的函数（同 host.test）；工作目录是 web/
let goCodes: string[];
beforeAll(async () => {
	const fs = (await import("node:fs" as string)) as {
		readFileSync(path: string, encoding: "utf8"): string;
	};
	const src = fs.readFileSync("../internal/threads/swap.go", "utf8");
	goCodes = [...src.matchAll(/^\s*SwapFail\w+\s*=\s*"([a-z_]+)"/gm)].map(
		(m) => m[1] as string,
	);
});

function lookup(dict: unknown, key: string): unknown {
	return key
		.split(".")
		.reduce<unknown>(
			(o, k) =>
				o && typeof o === "object"
					? (o as Record<string, unknown>)[k]
					: undefined,
			dict,
		);
}

// 服务端写进 swap_ops.error_code 的失败码（threads.SwapFail*）是 OrbSwap.errorCode 与 ThreadWorkspace.errorCode
// 的全部取值：每一个都要有热换文案，恢复失败也不能退到「未知原因」。
describe("搬迁 / 恢复失败码与服务端一致", () => {
	it("读到了服务端的失败码", () => {
		expect(goCodes.length).toBeGreaterThanOrEqual(10);
		expect(goCodes).toContain("threads_changed");
	});

	it("每个 SwapFail* 都在 SWAP_FAIL_CODES 里且两种语言都有文案", () => {
		for (const code of goCodes) {
			expect(SWAP_FAIL_CODES).toContain(code);
			for (const dict of [zh, en]) {
				expect(lookup(dict, `orbSwap.fail.${code}`), code).toEqual(
					expect.any(String),
				);
			}
		}
	});

	it("恢复失败：每个 SwapFail* 都有文案，恢复专有的码取 workspace.restoreFail", () => {
		for (const code of goCodes) {
			const key = restoreFailLabel(code);
			expect(key, code).not.toBe("workspace.restoreFail.unknown");
			for (const dict of [zh, en]) {
				expect(lookup(dict, key), key).toEqual(expect.any(String));
			}
		}
		for (const code of RESTORE_FAIL_CODES) {
			expect(goCodes).toContain(code);
			expect(restoreFailLabel(code)).toBe(`workspace.restoreFail.${code}`);
		}
		expect(restoreFailLabel("threads_changed")).toBe(
			"workspace.restoreFail.threads_changed",
		);
		expect(restoreFailLabel("brand_new")).toBe("workspace.restoreFail.unknown");
		expect(restoreFailLabel(undefined)).toBe("workspace.restoreFail.unknown");
	});
});
