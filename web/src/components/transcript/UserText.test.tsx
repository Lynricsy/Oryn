/**
 * 用户气泡正文：原子渲染成 chip（原文留在可选中的透明层里）、`<ATT>` 块是可折叠卡片、过长折叠；
 * Core 的 richText 里线程级密钥只显示编号，值从不出现。
 */
import { fireEvent, render, screen, within } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { GLYPH } from "../../lib/composer-glyphs";
import { tokenPillClass } from "../../lib/token-style";
import { queryWrapper } from "../../test/query";
import { TranscriptContext, type TranscriptContextValue } from "./context";
import { MessageView } from "./MessageView";
import { TokenEnvContext } from "./token-env";
import { UserText } from "./UserText";

afterEach(() => {
	vi.restoreAllMocks();
});

const ctx: TranscriptContextValue = {
	threadId: "T-user-text",
	toolResults: new Map(),
	liveTools: {},
	subagents: {},
	openSubagent: () => {},
	forkFrom: () => {},
	rewindTo: () => {},
	labelEntry: () => {},
};

function chips(container: HTMLElement) {
	return [...container.querySelectorAll<HTMLElement>("[data-token]")].map(
		(el) => ({
			kind: el.dataset.token,
			raw: el.querySelector("[data-raw]")?.textContent,
			shown: [...el.children]
				.filter((c) => !c.hasAttribute("data-raw"))
				.map((c) => c.textContent)
				.join(""),
		}),
	);
}

describe("UserText", () => {
	it("原子渲染成带图标的 chip，原文留在透明层；其余字符原样", () => {
		const { container } = render(
			<UserText text="用 @s:github-token 看 [Image #1]，参考 pr://12 与 @src/app.ts 的 **重点**" />,
		);
		expect(chips(container)).toEqual([
			{
				kind: "secret",
				raw: "@s:github-token",
				shown: `${GLYPH.secret}#github-token`,
			},
			{ kind: "image", raw: "[Image #1]", shown: `${GLYPH.image}#1` },
			{ kind: "mention", raw: "pr://12", shown: `${GLYPH.pr}#12` },
			{
				kind: "file",
				raw: "@src/app.ts",
				shown: `${GLYPH.mentionFile}app.ts`,
			},
		]);
		// 图标与标签不可选中，复制时只带上原文层
		const secret = container.querySelector(
			"[data-token=secret]",
		) as HTMLElement;
		for (const c of secret.children)
			if (!c.hasAttribute("data-raw")) expect(c).toHaveClass("select-none");
		// 粗体记号照常显示、变淡
		const markers = [...container.querySelectorAll(".text-faint")].map(
			(el) => el.textContent,
		);
		expect(markers).toEqual(["**", "**"]);
		expect(container.textContent).toContain("，参考 ");
	});

	it("普通文本不出 chip", () => {
		const { container } = render(
			<UserText text="发到 me@example.com，@张三 看下 x^2 与 http://a.dev/pr://1" />,
		);
		expect(container.querySelector("[data-token]")).toBeNull();
		expect(container.textContent).toContain("me@example.com");
	});

	it("线程级密钥没有编号时显示「密钥」，不显示 id", () => {
		const { container } = render(<UserText text="用 @s:e-abc123 登录" />);
		const chip = container.querySelector("[data-token=secret]") as HTMLElement;
		expect(within(chip).getByText("密钥")).toBeVisible();
	});

	it("<ATT> 块是卡片：头上 #N 与行数，点开看原文，原文层保留整块", () => {
		const { container } = render(
			<UserText
				text={'看日志\n<ATT id="2">\nline 1\nline 2\nline 3\n</ATT>\n怎么修'}
			/>,
		);
		const card = screen.getByTestId("att-card");
		const toggle = within(card).getByRole("button", { name: /#2\s*3 行/ });
		expect(toggle).toHaveAttribute("aria-expanded", "false");
		expect(card.querySelector("[data-raw]")?.textContent).toBe(
			'<ATT id="2">\nline 1\nline 2\nline 3\n</ATT>',
		);
		// 收起时只有透明的原文层，没有展开的正文
		expect(card.querySelectorAll("[data-raw]")).toHaveLength(1);
		expect(within(card).queryByTestId("att-body")).toBeNull();
		fireEvent.click(toggle);
		expect(toggle).toHaveAttribute("aria-expanded", "true");
		expect(within(card).getByText(/line 2/)).toBeVisible();
		expect(
			[...card.querySelectorAll("[data-raw]")].map((el) => el.textContent),
		).toEqual(['<ATT id="2">\n', "\n</ATT>"]);
		expect(container.textContent).toContain("怎么修");
	});

	it("过长的消息折叠，可以展开全部", () => {
		vi.spyOn(HTMLElement.prototype, "scrollHeight", "get").mockReturnValue(900);
		vi.spyOn(HTMLElement.prototype, "clientHeight", "get").mockReturnValue(320);
		Element.prototype.scrollIntoView = vi.fn();
		const text = Array.from({ length: 40 }, (_, i) => `第 ${i + 1} 行`).join(
			"\n",
		);
		render(<UserText text={text} />);
		const body = screen.getByTestId("user-text");
		expect(body).toHaveAttribute("data-folded", "true");
		const toggle = screen.getByRole("button", { name: "展开全部（40 行）" });
		fireEvent.click(toggle);
		expect(body).not.toHaveAttribute("data-folded");
		expect(screen.getByRole("button", { name: "收起" })).toBeVisible();
	});

	it("药丸与输入框占位同款配色；PR 按当前仓库写短标签、可点开、悬停看完整地址", () => {
		const { container } = render(
			<TokenEnvContext.Provider value={{ repo: "acme/web" }}>
				<UserText text="修 pr://acme/web/24 顺带 issue://other/lib/3 看 @src/lib/app.ts" />
			</TokenEnvContext.Provider>,
		);
		const same = screen.getByRole("link", { name: "#24" });
		expect(same).toHaveAttribute("href", "https://github.com/acme/web/pull/24");
		expect(same).toHaveAttribute("title", "pr://acme/web/24");
		expect(same.className).toContain(tokenPillClass("mention", "vcs"));
		expect(screen.getByRole("link", { name: "lib#3" })).toHaveAttribute(
			"href",
			"https://github.com/other/lib/issues/3",
		);
		const file = container.querySelector("[data-token=file]") as HTMLElement;
		expect(file).toHaveAttribute("title", "src/lib/app.ts");
		expect(file.className).toContain(tokenPillClass("mention", "files"));
		expect(file.querySelector("[data-raw]")?.textContent).toBe(
			"@src/lib/app.ts",
		);
	});

	it("模型药丸用目录显示名的短名加级别，悬停是完整 selector，复制仍是原文", () => {
		const { container } = render(
			<TokenEnvContext.Provider
				value={{
					modelName: (s) =>
						s.startsWith("anthropic/claude-opus-5-5")
							? "Claude Opus 5.5"
							: undefined,
				}}
			>
				<UserText text="让 ^anthropic/claude-opus-5-5:high 复核" />
			</TokenEnvContext.Provider>,
		);
		const pill = container.querySelector("[data-token=model]") as HTMLElement;
		expect(within(pill).getByText("Opus 5.5 · high")).toBeVisible();
		expect(pill).toHaveAttribute("title", "anthropic/claude-opus-5-5:high");
		expect(pill.querySelector("[data-raw]")?.textContent).toBe(
			"^anthropic/claude-opus-5-5:high",
		);
	});
});

describe("用户消息的 richText", () => {
	it("线程级密钥（content 里是空串）按 richText 显示成 #n chip，不出现值", () => {
		const message = {
			role: "user",
			content: [{ type: "text", text: "用  登录 ^anthropic/opus" }],
			richText: [
				"用 ",
				{ type: "secret", id: "e-abc123", n: 1, ephemeral: true },
				" 登录 ",
				{
					type: "model",
					selector: "anthropic/opus",
					name: "Opus 5.5",
					agent: "m1",
				},
			],
		};
		const { container } = render(
			<TranscriptContext.Provider value={ctx}>
				<MessageView message={message} live={false} entryId="U1" />
			</TranscriptContext.Provider>,
			{ wrapper: queryWrapper() },
		);
		expect(chips(container)).toEqual([
			{ kind: "secret", raw: "@s:e-abc123", shown: `${GLYPH.secret}#1` },
			expect.objectContaining({ kind: "model", raw: "^anthropic/opus" }),
		]);
		expect(screen.getByText("Opus 5.5")).toBeVisible();
	});
});
