import { expect, it } from "vitest";
import type { components } from "../api/schema";
import { handleOrbFetch } from "./orbfs";

it("同大小覆盖无 patch 的 data.bin 时，模拟 status 和 diff 返回相同的新版本", async () => {
	const base = "http://localhost/api/v1/orbs/git-content-version/";
	async function version() {
		const status = await handleOrbFetch(new Request(`${base}git/status`));
		const diff = await handleOrbFetch(
			new Request(`${base}git/diff?path=data.bin`),
		);
		const s: components["schemas"]["GitStatus"] = await status?.json();
		const d: components["schemas"]["GitFileDiff"] = await diff?.json();
		expect(d.patch).toBe("");
		expect(d.contentVersion).toEqual(expect.any(String));
		expect(s.files.find((f) => f.path === "data.bin")?.contentVersion).toBe(
			d.contentVersion,
		);
		return d.contentVersion;
	}
	const file = `${base}fs/file?path=~/workspace/repo/data.bin`;
	const initial = await handleOrbFetch(new Request(file));
	if (!initial?.ok) throw new Error("无法读取 data.bin");
	const data = new Uint8Array(await initial.arrayBuffer());
	const before = await version();
	data[1] = (data[1] ?? 0) ^ 1;
	async function writeAndReadVersion() {
		const result = await handleOrbFetch(
			new Request(file, { method: "PUT", body: data }),
		);
		expect(result?.ok).toBe(true);
		return version();
	}
	const after = await writeAndReadVersion();
	expect(after).not.toBe(before);
	expect(await writeAndReadVersion()).toBe(after);
});
