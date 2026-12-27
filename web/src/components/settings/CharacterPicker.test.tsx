/** 选头像里自己做的角色：换上、换回以前的样子、删掉后撤销、从「最近删除」恢复。接口用 mock 的角色库。 */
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
import { CharacterPicker } from "./CharacterPicker";

/** 一个 Bot 的头像，由角色库改。 */
let worn: Avatar;
let failing: boolean;

beforeEach(() => {
	worn = {};
	failing = false;
	const library = new MockCharacters({
		wearers: (id) => (worn.avatarCharacter === id ? ["bot_primary"] : []),
		wear: (_bot, look) => {
			worn = look;
		},
	});
	vi.stubGlobal("fetch", async (input: Request) => {
		const url = new URL(input.url, "http://x");
		// 「最近删除」回来得晚：角色已经从列表里拿掉，删除还没算完
		if (url.searchParams.get("deleted"))
			await new Promise((ok) => setTimeout(ok, 30));
		if (failing) return Response.json({ code: "x" }, { status: 500 });
		return (
			library.handle(
				url.pathname.replace("/api/v1/", ""),
				input.method,
				url.searchParams,
			) ?? Response.json({ code: "not_found" }, { status: 404 })
		);
	});
});
afterEach(() => {
	cleanup();
	vi.unstubAllGlobals();
	toastsStore.setState(toastsStore.getInitialState(), true);
});

function mount() {
	const client = new QueryClient({
		defaultOptions: { queries: { retry: false } },
	});
	const onGone = vi.fn();
	const view = () => (
		<QueryClientProvider client={client}>
			<CharacterPicker
				value={worn.avatarCharacter}
				busy={false}
				onGone={onGone}
				onChange={async (next) => {
					worn = next;
					rerender(view());
					return true;
				}}
			/>
		</QueryClientProvider>
	);
	const { rerender } = render(view());
	return { onGone, sync: () => rerender(view()) };
}

const own = () => screen.findByRole("button", { name: "耳机水獭" });
const face = async () =>
	(await own()).querySelector("img")?.getAttribute("src");

describe("自己做的角色", () => {
	it("跟在自带的后面，点一下就换上；没选中时没有换版和删除", async () => {
		mount();
		fireEvent.click(await own());
		expect(worn).toEqual({ avatarCharacter: MOCK_CHARACTER_ID });
		expect((await own()).getAttribute("aria-pressed")).toBe("true");
		await screen.findByRole("button", { name: "以前的样子" });
		fireEvent.click(screen.getByRole("button", { name: "白狐" }));
		expect(screen.queryByRole("button", { name: "删除" })).toBeNull();
	});

	it("换回以前的样子，再换回来", async () => {
		mount();
		fireEvent.click(await own());
		const now = await face();
		for (const [name, same] of [
			["第 1 版", false],
			["第 2 版", true],
		] as const) {
			fireEvent.click(
				await screen.findByRole("button", { name: "以前的样子" }),
			);
			const old = await screen.findByRole("button", { name });
			await waitFor(() => expect(old).toHaveProperty("disabled", false));
			fireEvent.click(old);
			await waitFor(async () => expect((await face()) === now).toBe(same));
		}
	});

	it("删掉后能撤销，也能在「最近删除」里恢复，还给原来的 Bot", async () => {
		const { onGone, sync } = mount();
		fireEvent.click(await own());
		for (const back of ["撤销", "最近删除"]) {
			fireEvent.click(await screen.findByRole("button", { name: "删除" }));
			await waitFor(() =>
				expect(screen.queryByRole("button", { name: "耳机水獭" })).toBeNull(),
			);
			expect(worn).toEqual({});
			await waitFor(() =>
				expect(toastsStore.getState().toasts.at(-1)?.action?.label).toBe(
					"撤销",
				),
			);
			if (back === "撤销") {
				act(() => toastsStore.getState().toasts.at(-1)?.action?.run());
				toastsStore.setState(toastsStore.getInitialState(), true);
			} else {
				fireEvent.click(await screen.findByRole("button", { name: back }));
				await screen.findByText("剩 30 天");
				fireEvent.click(screen.getByRole("button", { name: "恢复" }));
			}
			await own();
			expect(worn.avatarCharacter).toBe(MOCK_CHARACTER_ID);
			sync();
		}
		expect(onGone).toHaveBeenCalledTimes(2);
		await waitFor(() =>
			expect(screen.queryByRole("button", { name: "最近删除" })).toBeNull(),
		);
	});

	it("没删成时说明，角色还在", async () => {
		mount();
		fireEvent.click(await own());
		const remove = await screen.findByRole("button", { name: "删除" });
		failing = true;
		fireEvent.click(remove);
		await waitFor(() =>
			expect(toastsStore.getState().toasts.at(-1)?.text).toBe(
				"没有改成，请再试一次",
			),
		);
		expect(await own()).toBeTruthy();
	});
});
