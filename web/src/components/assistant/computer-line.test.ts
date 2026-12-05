import { describe, expect, it } from "vitest";
import type { BotComputer } from "../../api/bot-queries";
import type { Orb } from "../../api/client";
import { computerLine } from "./computer-line";

type Desktop = NonNullable<Orb["desktop"]>;
type Control = NonNullable<Desktop["control"]>;

const shared: BotComputer = {
	orbId: "orb_1",
	state: "ready",
	toolsReady: true,
	binding: "shared",
	shared: true,
	screen: "main",
};

function orb(patch: Partial<Orb> = {}): Orb {
	return { id: "orb_1", state: "ready", stateChangedAt: 1, ...patch } as Orb;
}

function desktop(control?: Partial<Control>): Desktop {
	return {
		displayReady: true,
		browser: "running",
		...(control
			? { control: { state: "idle", userHeld: false, ...control } }
			: {}),
	} as Desktop;
}

describe("computerLine", () => {
	it("不用电脑 → 还没有 / 已不在", () => {
		expect(
			computerLine({ toolsReady: false, binding: "none" }, undefined),
		).toBe("unused");
		expect(
			computerLine({ toolsReady: false, binding: "shared" }, undefined),
		).toBe("none");
		expect(
			computerLine({ toolsReady: false, binding: "orb_gone" }, undefined),
		).toBe("gone");
		// 实时 orb 已删除
		expect(
			computerLine({ ...shared, binding: "orb_1" }, orb({ state: "deleted" })),
		).toBe("gone");
	});

	it("控制状态的优先级：录演示 > 等你操作 > 你接管着 > 正在用 > 空闲", () => {
		const at = (c: Partial<Control>) =>
			computerLine(shared, orb({ desktop: desktop(c) }));
		expect(
			at({
				state: "user",
				userHeld: true,
				demo: { state: "recording", startedAt: 1 },
			}),
		).toBe("recording");
		expect(at({ state: "ask", userHeld: true })).toBe("ask");
		expect(at({ state: "user", userHeld: true })).toBe("user");
		expect(at({ state: "agent" })).toBe("busy");
		expect(at({ state: "idle" })).toBe("idle");
		// 旧 orbd 不报控制状态
		expect(computerLine(shared, orb({ desktop: desktop() }))).toBe("idle");
		// 录完还没取走的演示不算在录
		expect(at({ demo: { state: "stopped", startedAt: 1 } })).toBe("idle");
	});

	it("orb 状态：冻结 / 停机休眠，过渡中启动中，失败；实时 orb 先于状态接口", () => {
		expect(computerLine(shared, orb({ state: "frozen" }))).toBe("asleep");
		expect(computerLine(shared, orb({ state: "stopping" }))).toBe("asleep");
		expect(computerLine(shared, orb({ state: "waking" }))).toBe("starting");
		expect(computerLine(shared, orb({ state: "spawning" }))).toBe("starting");
		expect(computerLine(shared, orb({ state: "failed" }))).toBe("failed");
		expect(computerLine({ ...shared, state: "frozen" }, undefined)).toBe(
			"asleep",
		);
		expect(computerLine(shared, undefined)).toBe("idle");
	});

	it("多屏：看这个 Bot 自己的屏；没上报过的非 main 屏按休眠算", () => {
		const mine = { ...shared, screen: "rsch" };
		const screens = (state: "ready" | "parked" | "starting" | "failed") =>
			orb({
				desktop: desktop({ state: "agent" }),
				screens: [
					{ id: "main", state: "ready" },
					{ id: "rsch", state, desktop: desktop({ state: "ask" }) },
				],
			});
		expect(computerLine(mine, screens("ready"))).toBe("ask");
		expect(computerLine(mine, screens("parked"))).toBe("asleep");
		expect(computerLine(mine, screens("starting"))).toBe("starting");
		expect(computerLine(mine, screens("failed"))).toBe("starting");
		// 主 Bot 的屏取顶层桌面
		expect(computerLine(shared, screens("ready"))).toBe("busy");
		expect(
			computerLine(mine, orb({ desktop: desktop({ state: "agent" }) })),
		).toBe("asleep");
	});
});
