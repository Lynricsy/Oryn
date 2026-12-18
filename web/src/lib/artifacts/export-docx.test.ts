import { strFromU8, unzipSync } from "fflate";
import { describe, expect, it } from "vitest";
import { type DocxBlock, docxPlan, exportDocx } from "./export-docx";
import { rasterInfo } from "./office-images";
import { tinyPng } from "./slides-fixture";

const FIXTURE = `# 周报

## 进展

### 细节

正文有 **加粗**、*斜体*、~~删除~~ 和 \`code\`，以及[官网](https://example.com/a?b=1)。
第二行。

- 一
- 二
  1. 子一
- [x] 完成

| 名称 | 数量 | 备注 |
| :-- | --: | :-: |
| 苹果 | 3 | 红 |
| 梨 | 5 |

\`\`\`go
fmt.Println("hi")
return
\`\`\`

> 引用的话

---

![图](images/a.png)

<div>原生 HTML 不导出</div>
`;

function texts(b: DocxBlock): string {
	if (!("inlines" in b)) return "";
	return b.inlines
		.map((i) =>
			i.kind === "text"
				? i.text
				: i.kind === "link"
					? i.children.map((s) => s.text).join("")
					: "",
		)
		.join("");
}

describe("docxPlan", () => {
	const plan = docxPlan(FIXTURE);

	it("标题层级", () => {
		expect(
			plan.flatMap((b) =>
				b.kind === "heading" ? [[b.level, texts(b)] as const] : [],
			),
		).toEqual([
			[1, "周报"],
			[2, "进展"],
			[3, "细节"],
		]);
	});

	it("行内样式、超链接地址、软换行", () => {
		const p = plan.find((b) => b.kind === "paragraph");
		expect(p?.kind).toBe("paragraph");
		if (p?.kind !== "paragraph") return;
		expect(p.inlines).toContainEqual({
			kind: "text",
			text: "加粗",
			bold: true,
		});
		expect(p.inlines).toContainEqual({
			kind: "text",
			text: "斜体",
			italic: true,
		});
		expect(p.inlines).toContainEqual({
			kind: "text",
			text: "删除",
			strike: true,
		});
		expect(p.inlines).toContainEqual({
			kind: "text",
			text: "code",
			code: true,
		});
		expect(p.inlines).toContainEqual({
			kind: "link",
			url: "https://example.com/a?b=1",
			children: [{ text: "官网" }],
		});
		expect(texts(p)).toContain("。 第二行。");
	});

	it("强调定界符紧挨中文与全角标点时仍导出为加粗（与查看器同一套 CJK 友好规则）", () => {
		const [p] = docxPlan("她叫她**「瓦沙嘉」**，冰之女皇。");
		expect(p?.kind === "paragraph" && p.inlines).toContainEqual({
			kind: "text",
			text: "「瓦沙嘉」",
			bold: true,
		});
	});

	it("列表：层级、有序与任务项", () => {
		const items = plan.filter((b) => b.kind === "list-item");
		expect(
			items.map((b) =>
				b.kind === "list-item" ? [texts(b), b.level, b.ordered, b.checked] : [],
			),
		).toEqual([
			["一", 0, false, null],
			["二", 0, false, null],
			["子一", 1, true, null],
			["完成", 0, false, true],
		]);
	});

	it("富块：告示与折叠按引用导出、标题加粗在前（没写标题用种类名）；步骤保留完成状态，数字卡片与标签照文字", () => {
		const plan = docxPlan(
			":::warning\n小心\n:::\n\n:::details 日志\n内容\n:::\n\n:::steps\n- ✓ 一\n- ✗ 二\n:::\n\n:::stats\n- 1 → 2 · 次数\n:::\n\n结论 [INFERENCE]",
		);
		const text = (b: (typeof plan)[number]) =>
			"inlines" in b
				? b.inlines.map((i) => ("text" in i ? i.text : "")).join("")
				: "";
		expect(
			plan.map((b) => [
				b.kind,
				b.quote ?? 0,
				text(b),
				"checked" in b ? b.checked : null,
			]),
		).toEqual([
			["paragraph", 1, "警告", null],
			["paragraph", 1, "小心", null],
			["paragraph", 1, "日志", null],
			["paragraph", 1, "内容", null],
			["list-item", 0, "一", true],
			["list-item", 0, "二", false],
			["list-item", 0, "1 → 2 +100% 次数", null],
			["paragraph", 0, "结论 [INFERENCE]", null],
		]);
		expect(plan[0]?.kind === "paragraph" && plan[0].inlines[0]).toMatchObject({
			bold: true,
		});
	});

	it("表格的行列数与对齐，缺的单元格补齐", () => {
		const t = plan.find((b) => b.kind === "table");
		expect(t?.kind).toBe("table");
		if (t?.kind !== "table") return;
		expect(t.rows).toHaveLength(3);
		for (const r of t.rows) expect(r).toHaveLength(3);
		expect(t.align).toEqual(["left", "right", "center"]);
		expect(t.rows[2]?.[2]).toEqual([]);
		expect(t.rows[1]?.[0]).toEqual([{ kind: "text", text: "苹果" }]);
	});

	it("代码块原文、引用、分隔线、图片；原生 HTML 跳过", () => {
		expect(plan).toContainEqual({
			kind: "code",
			lang: "go",
			text: 'fmt.Println("hi")\nreturn',
		});
		expect(plan).toContainEqual({
			kind: "paragraph",
			quote: 1,
			inlines: [{ kind: "text", text: "引用的话" }],
		});
		expect(plan).toContainEqual({ kind: "rule" });
		expect(plan).toContainEqual({
			kind: "paragraph",
			inlines: [{ kind: "image", src: "images/a.png", alt: "图" }],
		});
		expect(JSON.stringify(plan)).not.toContain("原生 HTML");
	});

	it("数学以源码导出、mermaid 是代码块；脚注引用按首次出现编号，内容按编号列在文末", () => {
		const p = docxPlan(
			[
				"能量 $E=mc^2$，见[^b]与[^a]，再见[^b]。",
				"",
				"$$",
				"\\int_0^1 x\\,dx",
				"$$",
				"",
				"```mermaid",
				"graph TD; A-->B",
				"```",
				"",
				"[^a]: 甲注",
				"[^b]: 乙注",
				"",
			].join("\n"),
		);
		expect(p[0]).toEqual({
			kind: "paragraph",
			inlines: [
				{ kind: "text", text: "能量 " },
				{ kind: "text", text: "E=mc^2", code: true },
				{ kind: "text", text: "，见" },
				{ kind: "text", text: "[1]" },
				{ kind: "text", text: "与" },
				{ kind: "text", text: "[2]" },
				{ kind: "text", text: "，再见" },
				{ kind: "text", text: "[1]" },
				{ kind: "text", text: "。" },
			],
		});
		expect(p).toContainEqual({
			kind: "code",
			lang: "latex",
			text: "\\int_0^1 x\\,dx",
		});
		expect(p).toContainEqual({
			kind: "code",
			lang: "mermaid",
			text: "graph TD; A-->B",
		});
		expect(p.slice(-3)).toEqual([
			{ kind: "rule" },
			{
				kind: "paragraph",
				inlines: [
					{ kind: "text", text: "[1] " },
					{ kind: "text", text: "乙注" },
				],
			},
			{
				kind: "paragraph",
				inlines: [
					{ kind: "text", text: "[2] " },
					{ kind: "text", text: "甲注" },
				],
			},
		]);
	});
});

describe("rasterInfo", () => {
	it("认出 PNG、GIF、JPEG 的尺寸", () => {
		expect(rasterInfo(tinyPng(640, 480))).toEqual({
			type: "png",
			width: 640,
			height: 480,
		});
		const gif = new Uint8Array([
			0x47, 0x49, 0x46, 0x38, 0x39, 0x61, 0x20, 1, 0x10, 0,
		]);
		expect(rasterInfo(gif)).toEqual({ type: "gif", width: 288, height: 16 });
		// SOI、一个 APP0 段（长度 4），然后 SOF0：高 0x0102、宽 0x0304
		const jpeg = new Uint8Array([
			0xff, 0xd8, 0xff, 0xe0, 0, 4, 0, 0, 0xff, 0xc0, 0, 17, 8, 1, 2, 3, 4, 3,
		]);
		expect(rasterInfo(jpeg)).toEqual({ type: "jpg", width: 772, height: 258 });
		expect(rasterInfo(new TextEncoder().encode("<svg/>"))).toBeNull();
	});
});

describe("exportDocx", () => {
	it("生成非空的 .docx；取不到的图片记进 missing", async () => {
		const read: string[] = [];
		const { blob, missing } = await exportDocx({
			title: "周报",
			markdown: `${FIXTURE}\n![坏图](images/gone.png)\n`,
			readFile: async (path) => {
				read.push(path);
				if (path === "images/a.png") return tinyPng(1200, 600);
				throw new Error("not found");
			},
		});
		expect(blob.size).toBeGreaterThan(0);
		expect(read.toSorted()).toEqual(["images/a.png", "images/gone.png"]);
		expect(missing).toEqual(["images/gone.png"]);
	});

	/** 导出后每个列表段落（按出现顺序、同一编号实例去重）在它那一级的起始编号。 */
	async function listStarts(markdown: string): Promise<string[]> {
		const { blob } = await exportDocx({
			title: "t",
			markdown,
			readFile: async () => {
				throw new Error("not found");
			},
		});
		const files = unzipSync(new Uint8Array(await blob.arrayBuffer()));
		const read = (name: string) => strFromU8(files[name] ?? new Uint8Array());
		const doc = read("word/document.xml");
		const numbering = read("word/numbering.xml");
		const seen = new Set<string>();
		const out: string[] = [];
		for (const [, lvl, id] of doc.matchAll(
			/<w:ilvl w:val="(\d+)"\/><w:numId w:val="(\d+)"\/>/g,
		)) {
			if (seen.has(`${id}`)) continue;
			seen.add(`${id}`);
			const num =
				new RegExp(`<w:num w:numId="${id}"[^>]*>([\\s\\S]*?)</w:num>`).exec(
					numbering,
				)?.[1] ?? "";
			out.push(
				new RegExp(
					`<w:lvlOverride w:ilvl="${lvl}">\\s*<w:startOverride w:val="(\\d+)"/>`,
				).exec(num)?.[1] ?? "?",
			);
		}
		return out;
	}

	it("有序列表保留 Markdown 的起始编号（WL2-02）", async () => {
		expect(await listStarts("前文\n\n4. 核对配置\n5. 提交申请\n")).toEqual([
			"4",
		]);
		// 被代码块打断后续写的第 2 步
		expect(
			await listStarts("1. 安装\n\n```sh\nmake\n```\n\n2. 运行\n"),
		).toEqual(["1", "2"]);
		// 嵌套的有序列表按它自己的起点（不从 1 开始的列表不能打断段落，前面空一行）
		expect(await listStarts("1. 一\n\n   3. 子三\n   4. 子四\n")).toEqual([
			"1",
			"3",
		]);
	});
});
