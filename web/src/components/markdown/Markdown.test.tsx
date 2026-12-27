import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { MemoryRouter } from "react-router";
import { describe, expect, it, vi } from "vitest";
import i18n from "../../i18n";
import {
	Markdown,
	type MarkdownEmbeds,
	type RelativeUrls,
	splitMarkdownBlocks,
} from "./Markdown";

describe("Markdown 富块", () => {
	it("告示有图标与标签（没写标题时是种类名），GitHub 告示同样；标签页可切换、键盘左右键移动", () => {
		const { container } = render(
			<Markdown
				text={
					":::warning 别直接推 main\n先开 PR。\n:::\n\n> [!TIP]\n> 用 rebase\n\n:::tab macOS\nbrew\n:::\n:::tab Linux\napt\n:::"
				}
			/>,
		);
		const callouts = [...container.querySelectorAll(".md-callout")];
		expect(
			callouts.map((c) => [
				c.getAttribute("data-directive"),
				c.querySelector(".md-callout-head")?.textContent,
				c.querySelector(".md-dir-body")?.textContent,
			]),
		).toEqual([
			["warning", "别直接推 main", "先开 PR。"],
			["tip", i18n.t("markdown.tip"), "用 rebase"],
		]);
		const tabs = screen.getAllByRole("tab");
		expect(tabs.map((t) => t.textContent)).toEqual(["macOS", "Linux"]);
		expect(screen.getByRole("tabpanel").textContent).toContain("brew");
		fireEvent.keyDown(tabs[0] as HTMLElement, { key: "ArrowRight" });
		expect(tabs[1]).toHaveAttribute("aria-selected", "true");
		expect(screen.getByRole("tabpanel").textContent).toContain("apt");
		expect(document.activeElement).toBe(tabs[1]);
	});

	it("流式中未闭合的标签组跟随最新一页；折叠是原生 details；步骤、数字卡片、树带上结构属性", () => {
		const { container } = render(
			<Markdown
				streaming
				text={
					":::details 日志\n很长\n:::\n\n:::steps\n- ✓ 一\n- ○ 二\n:::\n\n:::stats\n- 3 → 6 · 次数\n:::\n\n:::tree\n- src/\n  - a.ts\n:::\n\n:::tabs\n:::tab A\na\n:::\n:::tab B\nb"
				}
			/>,
		);
		expect(
			container.querySelector("details.md-fold > summary")?.textContent,
		).toBe("日志");
		const steps = [...container.querySelectorAll("[data-steps] > li")];
		expect(
			steps.map((li) => [li.getAttribute("data-status"), li.textContent]),
		).toEqual([
			["done", "一"],
			["pending", "二"],
		]);
		expect(
			[...container.querySelectorAll("[data-stat]")].map(
				(s) => `${s.getAttribute("data-stat")}:${s.textContent}`,
			),
		).toEqual(["before:3", "arrow:→", "after:6", "delta:+100%", "label:次数"]);
		expect(
			container.querySelector("[data-tree] > li[data-dir] > [data-node]")
				?.textContent,
		).toBe("src/");
		expect(screen.getByRole("tab", { selected: true }).textContent).toBe("B");
	});

	it("清洗照旧：富块之外的 data-* 与内嵌 HTML 的属性不放行", () => {
		const { container } = render(
			<Markdown
				document
				text={'<div data-directive="tabs" data-kind="tabs">x</div>'}
			/>,
		);
		expect(container.querySelector("[role=tablist]")).toBeNull();
	});
});

describe("Markdown 既有元素", () => {
	it("行内 <kbd>、<mark> 在聊天里也显示（其余 HTML 照旧不渲染）；数字列右对齐，作者写的对齐不动", () => {
		const { container } = render(
			<Markdown
				text={
					"按 <kbd>Ctrl</kbd>+<kbd>K</kbd>，<mark>重点</mark> <b>x</b>\n\n| 名字 | 耗时 | 备注 |\n| - | - | :-: |\n| a | 1,200ms | 12 |\n| b | — | 3 |"
				}
			/>,
		);
		expect(
			[...container.querySelectorAll("kbd")].map((k) => k.textContent),
		).toEqual(["Ctrl", "K"]);
		expect(container.querySelector("mark")?.textContent).toBe("重点");
		expect(container.querySelector("b")).toBeNull();
		const align = [
			...container.querySelectorAll("tbody tr:first-child td"),
		].map((td) => (td as HTMLElement).style.textAlign);
		expect(align).toEqual(["", "right", "center"]);
	});

	it("长代码默认收起、可展开；流式中不收；代码块路径标题；diff 逐行标出增删", async () => {
		const long = Array.from({ length: 30 }, (_, i) => `line ${i}`).join("\n");
		const { container, rerender } = render(
			<Markdown text={`\`\`\`\n${long}\n\`\`\``} />,
		);
		expect(container.querySelector(".md-code")).toHaveAttribute("data-folded");
		fireEvent.click(
			screen.getByRole("button", {
				name: i18n.t("markdown.expandCode", { count: 30 }),
			}),
		);
		expect(container.querySelector(".md-code")).not.toHaveAttribute(
			"data-folded",
		);
		rerender(<Markdown streaming text={`\`\`\`ts\n${long}\n\`\`\``} />);
		expect(container.querySelector(".md-code-fold")).toBeNull();
		// 文档模式经 rehype-raw 重建树，路径标题照样在
		rerender(<Markdown document text={"<b>x</b>\n\n```ts src/a.ts\nx\n```"} />);
		await waitFor(() =>
			expect(container.querySelector(".md-code-path")?.textContent).toBe(
				"src/a.ts",
			),
		);
		rerender(
			<Markdown text={"```diff\n@@ -1 +1 @@\n-old\n+new\n same\n```"} />,
		);
		expect(
			[...container.querySelectorAll(".md-diff-line")].map((l) =>
				l.getAttribute("data-diff"),
			),
		).toEqual(["hunk", "del", "add", null]);
	});

	it("文档标题带锚点（重名加序号），页内链接在正文内滚动；脚注区用界面语言", async () => {
		const scroll = vi.fn();
		Element.prototype.scrollIntoView = scroll;
		const { container } = render(
			<Markdown
				document
				text={
					"## 安装 Steps\n\n## 安装 Steps\n\n见 [上一节](#安装-steps)\n\n正文[^1]\n\n[^1]: 注"
				}
			/>,
		);
		expect(
			[...container.querySelectorAll(".md > h2")].map((h) => h.id),
		).toEqual(["user-content-安装-steps", "user-content-安装-steps-1"]);
		// `#` 锚点不进标题的可访问名
		expect(screen.getAllByRole("heading", { name: "安装 Steps" })).toHaveLength(
			2,
		);
		const link = screen.getByRole("link", { name: "上一节" });
		expect(link).not.toHaveAttribute("target");
		fireEvent.click(link);
		expect(scroll).toHaveBeenCalledTimes(1);
		document.documentElement.dataset.motion = "reduce";
		fireEvent.click(container.querySelector("sup a") as HTMLElement);
		delete document.documentElement.dataset.motion;
		expect(scroll.mock.lastCall?.[0]).toMatchObject({ behavior: "auto" });
		expect(container.querySelector("sup a")).toHaveAttribute(
			"data-footnote-ref",
		);
		expect(container.querySelector("section.footnotes h2")?.textContent).toBe(
			i18n.t("markdown.footnotes"),
		);
	});
});

describe("splitMarkdownBlocks", () => {
	const filler = `${"正文。".repeat(90)}\n\n`;

	it("富块体内的空行与围栏里的冒号行不切开；相邻的组成员与跨行 <details> 是一块", () => {
		const note = ":::note 标题\n第一段\n\n```\n:::\n```\n\n第二段\n:::";
		const tabs = ":::tab A\na\n:::\n\n:::tab B\nb\n:::";
		const fold = "<details><summary>x</summary>\n\n内容\n\n</details>";
		expect(
			splitMarkdownBlocks(`${filler}${note}\n\n${tabs}\n\n${fold}\n\n尾`),
		).toEqual([filler.trimEnd(), note, tabs, fold, "尾"]);
	});

	it("流式中未闭合的块一直是最后一块", () => {
		expect(splitMarkdownBlocks(`${filler}:::warning\n一\n\n二`).at(-1)).toBe(
			":::warning\n一\n\n二",
		);
	});
});

describe("Markdown", () => {
	it("单个换行渲染为换行（与 omp 自带 Web 端的 breaks: true 一致）", () => {
		const { container } = render(<Markdown text={"1\n2\n3"} />);
		expect(container.querySelectorAll("br")).toHaveLength(2);
		expect(container.querySelectorAll("p")).toHaveLength(1);
	});

	it("文档模式按 GitHub 渲染：内嵌 HTML 清洗后保留对齐与尺寸、脚本被剥掉，徽章换行不断行", async () => {
		const { container } = render(
			<Markdown
				document
				text={
					'<div align="center">\n\n<img src="https://x.test/logo.svg" width="88" onerror="alert(1)">\n\n# T\n\n[![CI](https://x.test/ci.svg)](https://x.test)\n[![Go](https://x.test/go.svg)](https://x.test)\n\n<script>alert(1)</script>\n\n</div>'
				}
			/>,
		);
		await waitFor(() =>
			expect(container.querySelector(".md-doc > div")).toHaveAttribute(
				"align",
				"center",
			),
		);
		const [logo, ...badges] = container.querySelectorAll("img");
		expect(logo?.getAttribute("width")).toBe("88");
		expect(logo?.hasAttribute("onerror")).toBe(false);
		expect(badges.map((b) => b.alt)).toEqual(["CI", "Go"]);
		expect(container.querySelector("br")).toBeNull();
		expect(container.querySelector("script")).toBeNull();
	});

	it("强调定界符紧挨中文与全角标点时仍成对（CJK 友好），英文规则不变", () => {
		const { container } = render(
			<Markdown
				text={
					'她叫她**「瓦沙嘉」（Vassaga）**，也就是~~「冰之女皇」~~。\n\na**"b"**c'
				}
			/>,
		);
		expect(
			[...container.querySelectorAll("strong")].map((s) => s.textContent),
		).toEqual(["「瓦沙嘉」（Vassaga）"]);
		expect(container.querySelector("del")?.textContent).toBe("「冰之女皇」");
		expect(container.textContent).toContain('a**"b"**c');
	});

	it("表格外包圆角容器，有序列表的 start 落到编号计数器上", () => {
		const { container } = render(
			<Markdown text={"| a | b |\n| - | - |\n| 1 | 2 |\n\n3. x\n4. y"} />,
		);
		expect(container.querySelector(".md-table > table")).not.toBeNull();
		const ol = container.querySelector("ol");
		expect(ol?.style.counterReset).toBe("md-ol 2");
		expect(ol?.querySelectorAll("li")).toHaveLength(2);
	});

	it("表格复制：Markdown 切原文（去掉列表缩进、保留行内格式），CSV 按 RFC 4180 加引号、<br> 记作换行", async () => {
		const writeText = vi.fn(async (_: string) => {});
		Object.defineProperty(navigator, "clipboard", {
			configurable: true,
			value: { writeText },
		});
		const table = '| 名 | 说明 |\n   | - | - |\n   | **a** | x, "y"<br>z |';
		render(<Markdown document text={`1. 列表\n\n   ${table}`} />);
		await waitFor(() => expect(document.querySelector("td br")).not.toBeNull());
		fireEvent.click(
			screen.getByRole("button", {
				name: i18n.t("markdownTable.copyMarkdown"),
			}),
		);
		await waitFor(() =>
			expect(writeText).toHaveBeenLastCalledWith(
				'| 名 | 说明 |\n| - | - |\n| **a** | x, "y"<br>z |',
			),
		);
		fireEvent.click(
			screen.getByRole("button", { name: i18n.t("markdownTable.copyCsv") }),
		);
		await waitFor(() =>
			expect(writeText).toHaveBeenLastCalledWith('名,说明\na,"x, ""y""\nz"'),
		);
		Reflect.deleteProperty(navigator, "clipboard");
	});

	it("文档首行的 YAML frontmatter 渲染成字段网格，不变成 setext 标题", () => {
		const { container } = render(
			<Markdown
				text={
					"---\nname: review\ndescription: Review a PR\nallowed-tools: [Read, Grep]\n---\n\n# Body"
				}
			/>,
		);
		const dl = container.querySelector("dl[data-frontmatter]");
		expect(
			[...(dl?.querySelectorAll("dt") ?? [])].map((d) => d.textContent),
		).toEqual(["name", "description", "allowed-tools"]);
		expect(
			[...(dl?.querySelectorAll("dd code") ?? [])].map((c) => c.textContent),
		).toEqual(["Read", "Grep"]);
		expect(container.querySelectorAll("h1, h2")).toHaveLength(1);
		expect(container.querySelector("h1")).toHaveTextContent("Body");
	});

	it("正文里的 --- 与解析不了的开头分隔线照常是 Markdown", () => {
		const { container } = render(
			<Markdown text={"Intro\n\n---\n\nname: x\n\n---\n\nend"} />,
		);
		expect(container.querySelector("dl[data-frontmatter]")).toBeNull();
		expect(container.querySelectorAll("hr")).toHaveLength(2);
		const nested = render(
			<Markdown text={"---\nmeta:\n  author: x\n---\n\nbody"} />,
		);
		expect(nested.container.querySelector("dl[data-frontmatter]")).toBeNull();
	});

	it("frontmatter 里的非法码点转义不打断渲染：整段回落成原文 Markdown", () => {
		const { container } = render(
			<Markdown text={'---\nname: "\\U00110000"\n---\n\nbody text'} />,
		);
		expect(container.querySelector("dl[data-frontmatter]")).toBeNull();
		expect(container).toHaveTextContent("body text");
	});

	const REL: RelativeUrls = {
		link: (h) => `/x/${h}`,
		image: (s) => `/img/${s}`,
	};
	const REL_TEXT =
		"[a](docs/a.md) [e](https://e.com) [h](#top)\n\n![i](p.png) ![w](https://e.com/w.png)";

	it("relativeTo：相对链接走站内 Link（不新开窗口），相对图片换地址，绝对地址不变，锚点留在页内", () => {
		const { container } = render(
			<MemoryRouter>
				<Markdown text={REL_TEXT} relativeTo={REL} />
			</MemoryRouter>,
		);
		const [rel, abs, hash] = container.querySelectorAll("a");
		expect(rel?.getAttribute("href")).toBe("/x/docs/a.md");
		expect(rel?.hasAttribute("target")).toBe(false);
		expect(abs?.getAttribute("href")).toBe("https://e.com");
		expect(abs?.getAttribute("target")).toBe("_blank");
		expect(hash?.getAttribute("href")).toBe("#top");
		expect(hash?.hasAttribute("target")).toBe(false);
		const [img, ext] = container.querySelectorAll("img");
		expect(img?.getAttribute("src")).toBe("/img/p.png");
		expect(ext?.getAttribute("src")).toBe("https://e.com/w.png");
	});

	it("<picture> 按主题换图：srcset 里的相对地址与 <img> 同样解析，倍率、宽度与绝对地址不动；解析不出就不用这条", async () => {
		const text =
			'<picture>\n<source media="(prefers-color-scheme: dark)" srcset="img/dark.png, img/dark@2x.png 2x,https://x.test/d.png 3x">\n<source srcset="data:image/png;base64,AAAA 640w">\n<img alt="首图" src="img/light.png">\n</picture>';
		const srcsets = (el: HTMLElement) =>
			[...el.querySelectorAll("picture > source")].map((s) => [
				s.getAttribute("media"),
				s.getAttribute("srcset"),
			]);
		const relativeTo = {
			link: () => null,
			image: (src: string) => `/blob?path=${src}`,
		};
		const { container, rerender } = render(
			<Markdown document text={text} relativeTo={relativeTo} />,
		);
		await waitFor(() =>
			expect(srcsets(container)).toEqual([
				[
					"(prefers-color-scheme: dark)",
					"/blob?path=img/dark.png, /blob?path=img/dark@2x.png 2x, https://x.test/d.png 3x",
				],
				[null, "data:image/png;base64,AAAA 640w"],
			]),
		);
		rerender(<Markdown document text={text} />);
		expect(srcsets(container)).toEqual([
			[null, "data:image/png;base64,AAAA 640w"],
		]);
	});

	it("relativeTo 返回 null 时相对链接原样输出；相对图片无处可解析，不发请求，降级成文字", () => {
		const none: RelativeUrls = { link: () => null, image: () => null };
		for (const relativeTo of [none, undefined]) {
			const { container, unmount } = render(
				<Markdown text={REL_TEXT} relativeTo={relativeTo} />,
			);
			const a = container.querySelector("a");
			expect(a?.getAttribute("href")).toBe("docs/a.md");
			expect(a?.getAttribute("target")).toBe("_blank");
			// 相对图片按页面地址解析会落到主站的 SPA 路由（回 HTML，显示成破图），所以不渲染 <img>
			const imgs = [...container.querySelectorAll("img")].map((i) =>
				i.getAttribute("src"),
			);
			expect(imgs).toEqual(["https://e.com/w.png"]);
			expect(container.querySelector(".md-image-unresolved")).toHaveTextContent(
				"i",
			);
			expect(container.querySelector(".md-image-unresolved")).toHaveAttribute(
				"title",
				"p.png",
			);
			unmount();
		}
	});

	it("站内绝对路径与 http(s) 图片照常加载（不算相对地址）", () => {
		const { container } = render(
			<Markdown text={"![a](/api/v1/blobs/abc) ![b](https://e.com/b.png)"} />,
		);
		expect(
			[...container.querySelectorAll("img")].map((i) => i.getAttribute("src")),
		).toEqual(["/api/v1/blobs/abc", "https://e.com/b.png"]);
	});

	it("图表离屏再挂载不会闪回代码，同时可见的同图不共用 SVG 标识", async () => {
		const text = "```mermaid\nflowchart LR\n  A --> B\n```";
		vi.doMock("mermaid", () => ({
			default: {
				initialize: vi.fn(),
				render: async (id: string) => ({ svg: `<svg id="${id}"></svg>` }),
			},
		}));
		try {
			const first = render(<Markdown text={text} />);
			await waitFor(() =>
				expect(first.container.querySelector(".md-mermaid svg")).not.toBeNull(),
			);
			first.unmount();
			const next = render(<Markdown text={text} />);
			const svg = next.container.querySelector(".md-mermaid svg");
			expect(svg).not.toBeNull();
			const other = render(<Markdown text={text} />);
			await waitFor(() => {
				const second = other.container.querySelector(".md-mermaid svg");
				expect(second).not.toBeNull();
				expect(second?.id).not.toBe(svg?.id);
			});
		} finally {
			vi.doUnmock("mermaid");
		}
	});

	it("名字提及：正文里的整词换成芯片，反引号、链接与半个词里的不换", () => {
		const { container } = render(
			<Markdown
				text={
					"任务bg_1跑完了，`bg_1` 是代码，[bg_1](https://x.test) 是链接，xbg_1 不是，bg_12 也不是"
				}
				mentions={{
					names: ["bg_1"],
					render: (name) => <b data-testid="chip">{name}</b>,
				}}
			/>,
		);
		expect(screen.getAllByTestId("chip").map((c) => c.textContent)).toEqual([
			"bg_1",
		]);
		expect(container.querySelector("code")?.textContent).toBe("bg_1");
		expect(container.querySelector("a")?.textContent).toBe("bg_1");
	});
});

/** 假能力：把 Markdown 认出的引用画成可断言的标记；oryn 与其它 scheme 的链接返回 undefined，走缺省 `<a>`。 */
const FAKE: MarkdownEmbeds = {
	link: ({ target, text, solo, live }) =>
		/^[a-z]+:/.test(target) ? undefined : (
			<span
				data-testid="ref"
				data-kind="link"
				data-target={target}
				data-solo={String(solo)}
				data-live={String(live)}
			>
				{text}
			</span>
		),
	image: ({ target, solo }) =>
		target.startsWith("http") ? undefined : (
			<span
				data-testid="ref"
				data-kind="image"
				data-target={target}
				data-solo={String(solo)}
			/>
		),
	atom: ({ name, solo }) => (
		<span
			data-testid="ref"
			data-kind="atom"
			data-target={name}
			data-solo={String(solo)}
		/>
	),
	location: ({ path, line, text }) => (
		<span
			data-testid="ref"
			data-kind="location"
			data-target={`${path}#${line}`}
			data-solo="false"
		>
			{text}
		</span>
	),
	proc: ({ id }) => (
		<span
			data-testid="ref"
			data-kind="proc"
			data-target={id}
			data-solo="false"
		/>
	),
};

const refs = () =>
	screen.queryAllByTestId("ref").map((el) => ({
		kind: el.dataset.kind,
		target: el.dataset.target,
		solo: el.dataset.solo === "true",
	}));

describe("Markdown 内嵌与引用（embeds）", () => {
	it("独占一段：段落、列表项、引用块里只剩一个引用时是块级，句中是行内；块级段落不是 <p>", () => {
		render(
			<Markdown
				embeds={FAKE}
				text={
					"[a](src/a.ts)\n\n- ![b](out/b.png)\n- 见 [c](c.md) 文件\n\n> $$IMG1$$\n\n看 $$IMG2$$ 和 ![d](d.png)"
				}
			/>,
		);
		expect(refs()).toEqual([
			{ kind: "link", target: "src/a.ts", solo: true },
			{ kind: "image", target: "out/b.png", solo: true },
			{ kind: "link", target: "c.md", solo: false },
			{ kind: "atom", target: "IMG1", solo: true },
			{ kind: "atom", target: "IMG2", solo: false },
			{ kind: "image", target: "d.png", solo: false },
		]);
		const first = screen.getAllByTestId("ref")[0];
		expect(first?.closest("p")).toBeNull();
		expect(first?.closest("div.md-solo")).not.toBeNull();
	});

	it("目标取 mdast 的原始地址（尖括号、转义已处理，不百分号编码）；代码里的不处理", () => {
		render(
			<Markdown
				embeds={FAKE}
				text={"![x](<shots/a b.png>) [y](docs/\\(1\\).md) `$$IMG1$$`"}
			/>,
		);
		expect(refs().map((r) => r.target)).toEqual([
			"shots/a b.png",
			"docs/(1).md",
		]);
		expect(screen.getByText("$$IMG1$$").tagName).toBe("CODE");
	});

	it("$$IMG1$$ 不走 KaTeX，同一段里的 $$x^2$$ 仍是公式", async () => {
		const { container } = render(
			<Markdown embeds={FAKE} text={"看 $$IMG1$$ 与 $$x^2$$"} />,
		);
		await waitFor(() =>
			expect(container.querySelector(".katex")).not.toBeNull(),
		);
		expect(container.querySelectorAll(".katex")).toHaveLength(1);
		expect(refs()).toEqual([{ kind: "atom", target: "IMG1", solo: false }]);
	});

	it("只有令牌时不加载 KaTeX；没有能力的面保持原样（令牌仍按公式）", async () => {
		const { container, unmount } = render(
			<Markdown embeds={FAKE} text={"$$IMG1$$"} />,
		);
		expect(refs()).toEqual([{ kind: "atom", target: "IMG1", solo: true }]);
		expect(container.querySelector(".katex")).toBeNull();
		unmount();
		const plain = render(<Markdown text={"$$IMG1$$"} />);
		await waitFor(() =>
			expect(plain.container.querySelector(".katex")).not.toBeNull(),
		);
	});

	it("自定义 scheme 穿过清洗与 urlTransform，javascript: 仍被剥掉；没有能力时 oryn:// 照旧剥掉", () => {
		const { container, unmount } = render(
			<Markdown
				embeds={FAKE}
				text={
					"[t](oryn://thread/self) [i](issue://12) [f](file:///tmp/a.txt) [x](javascript:alert(1)) [v](vbscript:x)"
				}
			/>,
		);
		const hrefs = [...container.querySelectorAll("a")].map((a) =>
			a.getAttribute("href"),
		);
		expect(hrefs.slice(0, 3)).toEqual([
			"oryn://thread/self",
			"issue://12",
			"file:///tmp/a.txt",
		]);
		expect(hrefs.slice(3).some((h) => h?.includes("script"))).toBe(false);
		unmount();
		const plain = render(<Markdown text={"[t](oryn://thread/self)"} />);
		expect(plain.container.querySelector("a")?.getAttribute("href")).not.toBe(
			"oryn://thread/self",
		);
	});

	it("流式中：末段的引用标 live，未闭合的令牌尾巴先藏起", () => {
		const { container } = render(
			<Markdown embeds={FAKE} streaming text={"见 [a](a.md) 和 $$IM"} />,
		);
		expect(screen.getByTestId("ref").dataset.live).toBe("true");
		expect(container.textContent).not.toContain("$$IM");
	});
});

describe("对话正文里的尖括号", () => {
	const text = (source: string) =>
		render(<Markdown text={source} />).container.textContent?.trim();

	it.each([
		"用泛型 <T> 和 Option<T>，返回 Vec<u8>。",
		"把 <div> 换成 <section>，组件写 <Button onClick={go}>。",
		"占位符 <你的域名> 与 <path>",
		"成对的 <b>粗</b> 与落单的 <kbd> 都是文字",
	])("按字面显示：%s", (source) => {
		expect(text(source)).toBe(source);
	});

	it("行首的标签不吞掉后面的内容，其中的 Markdown 照常排版", () => {
		const { container } = render(
			<Markdown text={"<div>\n**粗体** 与 `码`\n</div>\n\n下一段"} />,
		);
		expect(container.textContent).toContain("<div>");
		expect(container.querySelector("strong")).toHaveTextContent("粗体");
		expect(container.querySelector("code")).toHaveTextContent("码");
	});

	it("脚本与事件处理器只是文字，不变成元素", () => {
		const source =
			'<script>alert(1)</script> <img src=x onerror="alert(1)"> <iframe src="https://evil.example"></iframe>';
		const { container } = render(<Markdown text={source} />);
		expect(container.querySelector("script, img, iframe")).toBeNull();
		expect(container.textContent).toContain("<script>alert(1)</script>");
	});

	it("排版用的行内标签仍生效", () => {
		const { container } = render(
			<Markdown
				text={"按 <kbd>Ctrl</kbd>，H<sub>2</sub>O，x<sup>2</sup><br>换行"}
			/>,
		);
		expect(container.querySelector("kbd")).toHaveTextContent("Ctrl");
		expect(container.querySelector("sub")).toHaveTextContent("2");
		expect(container.querySelector("sup")).toHaveTextContent("2");
		expect(container.querySelector("br")).not.toBeNull();
	});

	it("链接照旧：<https://…> 是链接，代码里的尖括号不变", () => {
		const { container } = render(
			<Markdown text={"<https://example.com/a> 与 `Vec<T>`"} />,
		);
		expect(container.querySelector("a")).toHaveAttribute(
			"href",
			"https://example.com/a",
		);
		expect(container.querySelector("code")).toHaveTextContent("Vec<T>");
	});

	it("html：GitHub 贴的 <img> 与 <details> 照排，脚本仍被清洗掉", async () => {
		const { container } = render(
			<Markdown
				html
				text={
					'<img width="400" alt="截图" src="https://example.com/a.png">\n\n<script>alert(1)</script><a href="javascript:alert(1)">x</a>'
				}
			/>,
		);
		await waitFor(() =>
			expect(container.querySelector("img")).toHaveAttribute(
				"src",
				"https://example.com/a.png",
			),
		);
		expect(container.querySelector("script")).toBeNull();
		expect(container.innerHTML).not.toContain("javascript:");
	});
});

describe("公式与价格", () => {
	it.each([
		["行内 $E=mc^2$，价格 $5 和 $10 不是公式", 1, "价格 $5 和 $10 不是公式"],
		["只要 $5，公式 $x+1$", 1, "只要 $5，公式"],
		["从 US$5 到 US$10，另见 $$y$$", 1, "从 US$5 到 US$10"],
	])("%s", async (source, formulas, literal) => {
		const { container } = render(<Markdown text={source} />);
		await waitFor(() =>
			expect(container.querySelectorAll(".katex")).toHaveLength(formulas),
		);
		expect(container.textContent).toContain(literal);
	});
});

describe("正文图片", () => {
	it("外链图片直接显示、不带来源地址；加载失败时说明，可重试、可打开原图", () => {
		const { container } = render(
			<Markdown text={"![架构图](https://example.com/arch.png)"} />,
		);
		const img = container.querySelector("img");
		expect(img).toHaveAttribute("referrerpolicy", "no-referrer");
		fireEvent.error(img as HTMLImageElement);
		expect(container.querySelector("img")).toBeNull();
		expect(container.textContent).toContain("架构图");
		expect(screen.getByRole("link")).toHaveAttribute(
			"href",
			"https://example.com/arch.png",
		);
		fireEvent.click(screen.getByRole("button"));
		expect(container.querySelector("img")).not.toBeNull();
	});

	it("内联图片能显示，别的 data: 仍被拦下", () => {
		const { container } = render(
			<Markdown
				text={
					"![a](data:image/png;base64,iVBORw0KGgo=) ![b](data:text/html;base64,PHNjcmlwdD4=)"
				}
			/>,
		);
		const srcs = [...container.querySelectorAll("img")].map((i) =>
			i.getAttribute("src"),
		);
		expect(srcs).toEqual(["data:image/png;base64,iVBORw0KGgo="]);
	});
});

describe("长代码块", () => {
	const code = `\`\`\`ts\n${Array.from({ length: 60 }, (_, i) => `const a${i} = ${i};`).join("\n")}\n\`\`\``;

	it("在眼前写完不自动收起；重新打开时才收起", () => {
		const live = render(<Markdown text={code} streaming />);
		live.rerender(<Markdown text={code} />);
		expect(live.container.querySelector("[data-folded]")).toBeNull();
		expect(live.container.querySelector(".md-code-fold")).not.toBeNull();
		live.unmount();
		const opened = render(<Markdown text={code} />);
		expect(opened.container.querySelector("[data-folded]")).not.toBeNull();
	});
});
