/** 助手路由（M44 / M46）：`assistantRoute` 不把 `rooms` 当线程；房间页上「当前 Bot」保持上次所选。 */
import { act, render, screen } from "@testing-library/react";
import { MemoryRouter, useNavigate } from "react-router";
import { describe, expect, it } from "vitest";
import {
	assistantRoute,
	PRIMARY_BOT_ID,
	roomPath,
	roomRoute,
	useCurrentBotId,
} from "./bots";

describe("assistantRoute / roomRoute", () => {
	it("rooms 不是线程 id；房间页是两段，也不误读", () => {
		expect(assistantRoute("/assistant/rooms")).toBeNull();
		expect(assistantRoute("/assistant/rooms/room_A")).toBeNull();
		expect(assistantRoute("/assistant/T-1")).toEqual({ threadId: "T-1" });
		expect(assistantRoute("/assistant/b/bot_x")).toEqual({ botId: "bot_x" });
		// Bot 线程页与它的子 agent 页：当前 Bot 是派出它的 Bot
		expect(assistantRoute("/assistant/b/bot_x/t/T-1")).toEqual({
			botId: "bot_x",
		});
		expect(assistantRoute("/assistant/b/bot_x/t/T-1/agent/a1")).toEqual({
			botId: "bot_x",
		});
	});

	it("roomRoute 只认 /assistant/rooms/<id>", () => {
		expect(roomRoute(roomPath("room_A"))).toBe("room_A");
		expect(roomRoute("/assistant/rooms/room_A/")).toBe("room_A");
		expect(roomRoute("/assistant/rooms")).toBeNull();
		expect(roomRoute("/assistant/T-1")).toBeNull();
	});
});

let go: (to: string) => void = () => undefined;
function Probe() {
	const navigate = useNavigate();
	go = (to) => void navigate(to);
	return <span data-testid="bot">{useCurrentBotId()}</span>;
}

describe("useCurrentBotId", () => {
	it("房间页沿用上次所选的 Bot；别的分区不覆盖它", async () => {
		render(
			<MemoryRouter initialEntries={["/assistant/b/bot_writer"]}>
				<Probe />
			</MemoryRouter>,
		);
		const bot = () => screen.getByTestId("bot").textContent;
		expect(bot()).toBe("bot_writer");
		act(() => go(roomPath("room_A")));
		expect(await screen.findByText("bot_writer")).toBeTruthy();
		act(() => go("/t/T-1"));
		expect(await screen.findByText(PRIMARY_BOT_ID)).toBeTruthy();
		act(() => go(roomPath("room_B")));
		expect(await screen.findByText("bot_writer")).toBeTruthy();
	});
});
