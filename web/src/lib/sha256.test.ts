import { createHash } from "node:crypto";
import { afterEach, expect, it, vi } from "vitest";
import { sha256Hex } from "./sha256";

afterEach(() => vi.unstubAllGlobals());

// 分组边界前后、空输入、多个分组；http 访问时没有 crypto.subtle
it("没有 crypto.subtle 时算出的摘要与标准实现一致", async () => {
	vi.stubGlobal("crypto", {});
	for (const n of [0, 1, 55, 56, 63, 64, 65, 119, 120, 1000, 70_000]) {
		const data = Uint8Array.from({ length: n }, (_, i) => (i * 131 + n) & 255);
		expect(await sha256Hex(data.buffer), String(n)).toBe(
			createHash("sha256").update(data).digest("hex"),
		);
	}
});
