import { afterEach, beforeEach, expect, it, vi } from "vitest";
import type { ArtifactElementEdit } from "../../api/artifact-queries";
import { landedEdit } from "./edit-landed";

const BASE =
	'<table><tr><td class="a" style="margin: 0">甲<b>乙</b></td></tr></table><p>1 &lt; 2</p>';
let versions: string[];

beforeEach(() => {
	versions = [BASE];
	vi.stubGlobal(
		"fetch",
		vi.fn(async (req: Request) => {
			const url = new URL(req.url);
			return url.pathname.endsWith("/file")
				? new Response(versions[Number(url.searchParams.get("version")) - 1])
				: Response.json({ head: versions.length });
		}),
	);
});
afterEach(() => vi.unstubAllGlobals());

const landed = (tag: string, change: Partial<ArtifactElementEdit>) =>
	landedEdit("A-1", {
		path: "index.html",
		offset: new TextEncoder().encode(BASE.slice(0, BASE.indexOf(`<${tag}`)))
			.length,
		tag,
		baseVersion: 1,
		...change,
	});
const RED = { color: "#ff0000", "font-size": "18px" };

it("只改样式：含子元素的表格单元格也认得出；中间别人改了别的文件不影响", async () => {
	// 还没有新版本：之后仍可能写进去
	expect(await landed("td", { style: RED })).toBeUndefined();
	const next = BASE.replace(
		"margin: 0",
		"margin: 0; color: #ff0000; font-size: 18px",
	);
	versions.push(BASE, next);
	expect(await landed("td", { style: RED })).toEqual({
		version: 3,
		delta: next.length - BASE.length,
	});
	expect(
		await landed("td", { style: { ...RED, "font-size": "20px" } }),
	).toBeNull();
});

it("改文字：按解码后的内容比；别处也变了就不算", async () => {
	const next = BASE.replace("1 &lt; 2", "3 &gt; 2 &amp; 1");
	versions.push(next);
	expect(await landed("p", { text: "3 > 2 & 1" })).toEqual({
		version: 2,
		delta: next.length - BASE.length,
	});
	expect(await landed("p", { text: "别的字" })).toBeNull();
	versions = [BASE, next.replace("甲", "丙")];
	expect(await landed("p", { text: "3 > 2 & 1" })).toBeNull();
	versions = [BASE, `${next}<!-- x -->`];
	expect(await landed("p", { text: "3 > 2 & 1" })).toBeNull();
});
