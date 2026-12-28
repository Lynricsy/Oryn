import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { characterKeys } from "../../api/character-queries";
import type { Schemas } from "../../api/client";
import { identityKeys } from "../../api/identity-queries";
import { AvatarTile } from "./AvatarTile";
import { AssistantAvatar, IdentityAvatar } from "./IdentityAvatar";

const PNG = "data:image/png;base64,AA==";
let fetches: string[];

beforeEach(() => {
	fetches = [];
	vi.stubGlobal("fetch", async (input: RequestInfo | URL) => {
		fetches.push(String(input instanceof Request ? input.url : input));
		return new Response(null, { status: 404 });
	});
});

afterEach(() => {
	vi.unstubAllGlobals();
});

const host = () => screen.getByTestId("host").firstElementChild as HTMLElement;

function inHost(node: React.ReactNode, qc = new QueryClient()) {
	return render(
		<QueryClientProvider client={qc}>
			<div data-testid="host">{node}</div>
		</QueryClientProvider>,
	);
}

describe("自己做的角色", () => {
	it("小头像取不下来时用静态头像", async () => {
		const qc = new QueryClient();
		const id = `chr_${"0".repeat(26)}`;
		qc.setQueryData(characterKeys.one(id), {
			v: 2,
			name: "水獭",
			avatar: { head: "/api/v1/characters/x/files/y" },
		} as never);
		inHost(
			<AvatarTile
				of="assistant"
				identity={{ avatarImage: PNG, avatarCharacter: id }}
				size={48}
				tone="accent"
				fallback="F"
			/>,
			qc,
		);
		const img = () => host().querySelector("img") as HTMLImageElement;
		await waitFor(() => expect(img().src).toContain("/files/y"));
		fireEvent.error(img());
		expect(img().src).toBe(PNG);
	});
});

describe("AvatarTile 形状", () => {
	it.each([
		["图片", { avatarImage: PNG }, "image"],
		["角色", { avatarImage: PNG, avatarCharacter: "fox" }, "character"],
		["不认识的角色", { avatarImage: PNG, avatarCharacter: "new" }, "image"],
		["字形", { avatarIcon: "🦊" }, "icon"],
		["未设置", undefined, "default"],
	] as const)("%s：缺省圆角方块，circle 为正圆", (_, identity, kind) => {
		const tile = inHost(
			<AvatarTile
				of="role"
				identity={identity}
				size={28}
				tone="accent"
				fallback="F"
			/>,
		);
		expect(host().getAttribute("data-avatar")).toBe(kind);
		expect(host().getAttribute("data-avatar-of")).toBe("role");
		expect(host().className).toContain("rounded-md");
		expect(host().className).not.toContain("rounded-full");
		tile.unmount();

		inHost(
			<AvatarTile
				of="assistant"
				identity={identity}
				size={20}
				tone="accent"
				fallback="F"
				shape="circle"
			/>,
		);
		expect(host().getAttribute("data-avatar-shape")).toBe("circle");
		expect(host().className).toContain("rounded-full");
		expect(host().className).not.toContain("rounded-md");
	});
});

describe("IdentityAvatar", () => {
	it("未设置时是品牌标；working 时光标闪", () => {
		inHost(<IdentityAvatar identity={undefined} of="agent" working />);
		expect(host().getAttribute("data-avatar")).toBe("default");
		expect(
			host().querySelector("[data-brand-caret]")?.getAttribute("class"),
		).toBe("caret-blink");
	});

	it("role 身份（带额外字段）按头像渲染，of 原样写出", () => {
		const face = { key: "k", role: "Mare", avatarIcon: "🌊" };
		inHost(<IdentityAvatar identity={face} of="role" size={28} />);
		expect(host().getAttribute("data-avatar")).toBe("icon");
		expect(host().getAttribute("data-avatar-of")).toBe("role");
		expect(host().textContent).toBe("🌊");
		expect(host().querySelector("[data-brand-caret]")).toBeNull();
	});

	it("给了默认字形：未设置时显示字形，不是品牌标；设了头像时头像优先", () => {
		const view = inHost(
			<IdentityAvatar identity={undefined} of="role" glyph="G" working />,
		);
		expect(host().getAttribute("data-avatar")).toBe("default");
		expect(host().textContent).toBe("G");
		expect(host().querySelector("[data-brand-caret]")).toBeNull();
		view.unmount();
		inHost(
			<IdentityAvatar identity={{ avatarIcon: "🌊" }} of="role" glyph="G" />,
		);
		expect(host().textContent).toBe("🌊");
	});

	it("全局助手未设置时是 sparkle 标记", () => {
		inHost(<IdentityAvatar identity={undefined} of="assistant" />);
		expect(host().getAttribute("data-avatar")).toBe("default");
		expect(host().querySelector("svg")).not.toBeNull();
		expect(host().querySelector("[data-brand-caret]")).toBeNull();
	});
});

describe("AssistantAvatar：不跟随 Agent 身份", () => {
	function seeded(
		assistant: Schemas["AgentIdentity"],
		agent: Schemas["AgentIdentity"],
	) {
		const qc = new QueryClient();
		qc.setQueryData(identityKeys.assistant, assistant);
		qc.setQueryData(identityKeys.agent, agent);
		return qc;
	}

	it("助手自己的头像优先", () => {
		inHost(
			<AssistantAvatar shape="circle" />,
			seeded({ avatarImage: PNG }, { avatarIcon: "🦊" }),
		);
		expect(host().getAttribute("data-avatar")).toBe("image");
		expect(host().getAttribute("data-avatar-of")).toBe("assistant");
		expect(host().className).toContain("rounded-full");
	});

	it("助手没设头像 → sparkle，不用 agent 的", () => {
		inHost(
			<AssistantAvatar />,
			seeded({ name: "小助手" }, { avatarIcon: "🦊" }),
		);
		expect(host().getAttribute("data-avatar")).toBe("default");
		expect(host().textContent).not.toContain("🦊");
		expect(host().querySelector("svg")).not.toBeNull();
		expect(host().className).toContain("rounded-md");
	});

	it("都没设 → sparkle；缓存新鲜时不请求", () => {
		inHost(<AssistantAvatar />, seeded({}, {}));
		expect(host().getAttribute("data-avatar")).toBe("default");
		expect(host().querySelector("[data-brand-caret]")).toBeNull();
		expect(fetches).toEqual([]);
	});
});
