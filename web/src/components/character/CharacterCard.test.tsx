/** 对话里制作角色的卡片：换上某一版、撤销，和做到一半时停下。接口用 mock 的角色库。 */
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import {
	act,
	cleanup,
	fireEvent,
	render,
	screen,
	waitFor,
} from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { MOCK_CHARACTER_ID, MockCharacters } from "../../mock/characters";
import { toastsStore } from "../../state/toasts";
import type { Avatar } from "../ui/AvatarTile";
import { CharacterCard } from "./CharacterCard";

const JOB = "chj_01HZX3J9Q4W8E5R6T7Y8U9ABC";

let worn: Avatar & { name?: string };
let library: MockCharacters;

beforeEach(() => {
	worn = { name: "小獭", avatarIcon: "🦦" };
	library = new MockCharacters({
		wearers: (id) => (worn.avatarCharacter === id ? ["bot_primary"] : []),
		wear: (_bot, look) => {
			worn = { name: worn.name, ...look };
		},
	});
	vi.stubGlobal("fetch", async (input: Request) => {
		const url = new URL(input.url, "http://x");
		const path = url.pathname.replace("/api/v1/", "");
		if (path === "settings/assistant-identity") return Response.json(worn);
		if (path === "bots/bot_primary/identity") {
			worn = await input.json();
			return Response.json({ id: "bot_primary", isPrimary: true, ...worn });
		}
		return (
			library.handle(path, input.method, url.searchParams) ??
			Response.json({ code: "not_found" }, { status: 404 })
		);
	});
});
afterEach(() => {
	cleanup();
	vi.unstubAllGlobals();
	toastsStore.setState(toastsStore.getInitialState(), true);
});

const mount = (n: 1 | 2 | 3) =>
	render(
		<QueryClientProvider
			client={
				new QueryClient({ defaultOptions: { queries: { retry: false } } })
			}
		>
			<CharacterCard jobId={JOB + n} title="红围巾" />
		</QueryClientProvider>,
	);
const version = async () => {
	const res = library.handle(
		`characters/${MOCK_CHARACTER_ID}`,
		"GET",
		new URLSearchParams(),
	);
	if (!res) throw new Error("没有这个角色");
	return (await res.json()).character.version;
};
const wear = async () => {
	mount(3);
	fireEvent.click(await screen.findByRole("button", { name: "换上" }));
	await screen.findByText("在用");
};
const undo = () =>
	act(() => toastsStore.getState().toasts.at(-1)?.action?.run());

describe("制作角色的卡片", () => {
	it("换上这一版，别的身份字段不动；撤销后头像和版本都回到原来的", async () => {
		library.handle(
			`characters/${MOCK_CHARACTER_ID}/versions/1/use`,
			"POST",
			new URLSearchParams(),
		);
		await wear();
		expect(worn).toEqual({ name: "小獭", avatarCharacter: MOCK_CHARACTER_ID });
		expect(await version()).toBe(2);
		await undo();
		await screen.findByRole("button", { name: "换上" });
		expect(worn).toEqual({ name: "小獭", avatarIcon: "🦦" });
		expect(await version()).toBe(1);
	});

	it("换上之后又另选了头像，撤销不盖掉它", async () => {
		await wear();
		worn = { name: "小獭", avatarIcon: "🍵" };
		await undo();
		await screen.findByRole("button", { name: "换上" });
		expect(worn.avatarIcon).toBe("🍵");
	});

	it("在画时看得到选中的草稿；图取不到时只留进度", async () => {
		mount(1);
		const draft = await screen.findByAltText("选中的草稿");
		expect(screen.getByRole("progressbar")).toBeTruthy();
		fireEvent.error(draft);
		expect(screen.queryByAltText("选中的草稿")).toBeNull();
		expect(screen.getByRole("progressbar")).toBeTruthy();
	});

	it("在画时写到第几张，停下之后留着花费", async () => {
		mount(1);
		await screen.findByText("在画 7 / 16");
		fireEvent.click(screen.getByRole("button", { name: "停下" }));
		await waitFor(() =>
			expect(screen.getByTestId("character-card").textContent).toContain(
				"停下了 · 约 $0.35",
			),
		);
		expect(screen.queryByRole("progressbar")).toBeNull();
	});
});
