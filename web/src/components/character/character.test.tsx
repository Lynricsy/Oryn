import { readdir } from "node:fs/promises";
import { act, cleanup, render } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { avatarSvg } from "./avatar";
import { BUILTIN_IDS, characterOf } from "./builtin";
import { CharacterAvatar } from "./CharacterAvatar";
import { CharacterStage } from "./CharacterStage";
import type { CharacterAction, CharacterPack } from "./format";
import { rigOf } from "./format";
import { stageFrame } from "./frame";
import { stageMarkup } from "./markup";
import { blend, poseAt, stillPose } from "./pose";

const ACTIONS: CharacterAction[] = [
	"idle",
	"run",
	"wait",
	"err",
	"done",
	"think",
	"read",
	"edit",
	"shell",
	"web",
	"call",
	"stretch",
	"sip",
	"yawn",
	"sleep",
	"poke",
];
const pack = (over: Partial<CharacterPack> = {}): CharacterPack => ({
	v: 1,
	name: "测试",
	colors: { fur: ["#112233", "#445566"] },
	parts: [
		{
			id: "tail",
			on: "body",
			layer: "back",
			pivot: [220, 200],
			idle: "sway",
			svg: '<path d="M0 0Z" fill="$fur"/>',
		},
		{ id: "skull", on: "head", svg: '<circle r="9" fill="url(#shine)"/>' },
	],
	gradients: {
		shine: {
			type: "radial",
			at: [170, 90],
			r: 40,
			stops: [
				[0, "$fur"],
				[1, "#ffffff", 0],
			],
		},
	},
	...over,
});
const dom = (svg: string) => {
	const el = document.createElement("div");
	el.innerHTML = `<svg>${svg}</svg>`;
	return el;
};

/** 自己推着走的时钟：`run(ms)` 走过一段时间，返回这段里画了几帧。 */
let now = 0;
let queue: FrameRequestCallback[] = [];
let drawn = 0;
function run(ms: number): number {
	drawn = 0;
	for (const end = now + ms; now < end; ) {
		now += 16;
		vi.advanceTimersByTime(16);
		const due = queue;
		queue = [];
		for (const cb of due) {
			drawn++;
			cb(now);
		}
	}
	return drawn;
}
let seen: ((visible: boolean) => void) | undefined;
beforeEach(() => {
	now = 1000;
	queue = [];
	vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout"] });
	vi.spyOn(performance, "now").mockImplementation(() => now);
	vi.stubGlobal("requestAnimationFrame", (cb: FrameRequestCallback) =>
		queue.push(cb),
	);
	vi.stubGlobal("cancelAnimationFrame", () => {
		queue = [];
	});
	vi.stubGlobal(
		"IntersectionObserver",
		class {
			constructor(cb: (e: { isIntersecting: boolean }[]) => void) {
				seen = (isIntersecting) => cb([{ isIntersecting }]);
			}
			observe() {}
			disconnect() {}
		},
	);
	document.documentElement.dataset.motion = "full";
});
afterEach(() => {
	cleanup();
	vi.useRealTimers();
	vi.unstubAllGlobals();
	vi.restoreAllMocks();
	delete document.documentElement.dataset.motion;
});

const stage = () =>
	document.querySelector<HTMLElement>('[data-testid="character-stage"]');
/** 画面里看得见的彩纸 / 电脑：靠它们的颜色变量认。 */
const visible = (paint: string) => {
	let el = stage()?.querySelector(`[fill="${paint}"]`) ?? null;
	for (; el && el !== stage(); el = el.parentElement)
		if (el.getAttribute("visibility") === "hidden") return false;
	return el !== null;
};
const LAPTOP = "var(--p-metal)";
const PAPER = "#f2b35d";
const CUP = "var(--p-cup)";

describe("角色画面", () => {
	it("每个自带角色的每个动作在任何时刻都画得出来", () => {
		for (const id of BUILTIN_IDS) {
			const rig = rigOf(characterOf(id) as CharacterPack, 2.4);
			for (const action of ACTIONS)
				for (const t of [0, 130, 900, 2650, 7300]) {
					const pose = poseAt(rig, action, t, t * 3);
					const half = blend(stillPose(rig, "idle"), pose, 0.5);
					const text = JSON.stringify([
						stageFrame(rig, pose),
						stageFrame(rig, half),
					]);
					expect(text, `${id} ${action} ${t}`).not.toMatch(
						/NaN|undefined|null|Infinity/,
					);
				}
		}
	});

	it("渐变按实例改名，颜色走变量", () => {
		const html = stageMarkup(rigOf(pack()), "a1");
		expect(html).toContain('id="a1-shine"');
		expect(html).toContain('fill="url(#a1-shine)"');
		expect(html).toContain('stop-color="var(--k-fur)"');
		expect(html).toContain('stop-opacity="0"');
		expect(html).not.toMatch(/\$fur|url\(#shine\)/);
	});

	it("跟着上级部件动，但画在自己的层", () => {
		const html = stageMarkup(
			rigOf(
				pack({
					parts: [
						{ id: "hair", on: "head", layer: "back", svg: "<g/>" },
						{
							id: "tip",
							on: "head",
							layer: "front",
							parent: "hair",
							svg: '<path id="tip"/>',
						},
						{ id: "skull", on: "head", svg: '<path id="skull"/>' },
					],
				}),
			),
			"a",
		);
		const root = dom(html);
		const tip = root.querySelector("#tip");
		const chain: string[] = [];
		for (let el = tip?.parentElement; el; el = el.parentElement)
			if (el.dataset.k) chain.push(el.dataset.k);
		expect(chain).toEqual(["p:tip", "p:hair", "head", "root"]);
		expect(html.indexOf('id="skull"')).toBeLessThan(html.indexOf('id="tip"'));
	});

	it("上级部件互相指着对方时不会卡住", () => {
		const parts = [
			{ id: "a", on: "head", parent: "b", svg: "<g/>" },
			{ id: "b", on: "head", parent: "a", svg: "<g/>" },
		] as const;
		expect(stageMarkup(rigOf(pack({ parts })), "x")).toContain("p:a");
	});

	it("角色跳起来时，固定在台面的部件不跟着跳", () => {
		const rig = rigOf(pack());
		const at = Array.from({ length: 12 }, (_, i) =>
			stageFrame(rig, poseAt(rig, "done", 700 + i * 60, null)),
		);
		const lift = (f: (typeof at)[number], key: string) =>
			Number(f[key]?.transform?.match(/translate\(0 ([-\d.]+)\)/)?.[1]);
		expect(Math.min(...at.map((f) => lift(f, "root")))).toBeLessThan(-5);
		for (const f of at)
			expect(lift(f, "root") + lift(f, "stage")).toBeCloseTo(0);
	});

	it("没有自己动法的细分动作沿用「在做」的动法", () => {
		const rig = rigOf(
			pack({ moves: { run: { ms: 1000, tail: { r: [0, 30, 0] } } } }),
		);
		expect(poseAt(rig, "read", 500, null).own.tail?.r).toBeCloseTo(30);
		expect(poseAt(rig, "wait", 500, null).own.tail).toBeUndefined();
	});
});

describe("小头像", () => {
	it("每个自带角色都有服务端用的静态小头像，不多不少", async () => {
		const files = await readdir("../internal/identity/characters");
		expect(files.map((f) => f.replace(".webp", "")).sort()).toEqual(
			[...BUILTIN_IDS].sort(),
		);
	});

	it("小尺寸描边，大尺寸不描", () => {
		expect(avatarSvg(pack(), 28, "idle", "a")).toContain("ch-edge");
		expect(avatarSvg(pack(), 64, "idle", "a")).not.toContain("ch-edge");
	});

	it("有单独的小画稿时，32 像素以内用它", () => {
		const p = pack({
			avatar: {
				small: {
					box: [0, 0, 64],
					parts: [{ id: "s", on: "head", svg: '<circle r="7.25"/>' }],
				},
			},
		});
		expect(avatarSvg(p, 32, "idle", "a")).toMatch(
			/viewBox="0 0 64 64".*7\.25/s,
		);
		expect(avatarSvg(p, 40, "idle", "a")).not.toContain("7.25");
	});

	it("只在出错时有的部件，平时的小头像里不出现", () => {
		const sweat = {
			id: "sweat",
			on: "head",
			layer: "hold",
			only: ["err"],
			svg: '<circle r="3.75"/>',
		} as const;
		const p = pack({ parts: [sweat] });
		const hidden = (mood: "idle" | "err") => {
			const drop = dom(avatarSvg(p, 28, mood, "a")).querySelector('[r="3.75"]');
			expect(drop).not.toBeNull();
			return drop?.closest('[visibility="hidden"]') != null;
		};
		expect(hidden("idle")).toBe(true);
		expect(hidden("err")).toBe(false);
	});

	it("两处同一个角色，渐变名不相同", () => {
		render(
			<>
				<CharacterAvatar character={pack()} size={28} />
				<CharacterAvatar character={pack()} size={28} />
			</>,
		);
		const ids = [...document.querySelectorAll("radialGradient")].map(
			(e) => e.id,
		);
		expect(ids).toHaveLength(2);
		expect(new Set(ids).size).toBe(2);
	});
});

describe("播放", () => {
	it("在做时拿出电脑；做完庆祝一次，然后回到空闲", () => {
		const { rerender } = render(<CharacterStage character="fox" state="run" />);
		run(600);
		expect(visible(LAPTOP)).toBe(true);
		rerender(<CharacterStage character="fox" state="done" />);
		run(900);
		expect(visible(PAPER)).toBe(true);
		run(1500);
		// 庆祝收尾到回空闲这一段，彩纸散完就不再出现
		for (let i = 0; i < 70; i++) {
			expect(visible(PAPER)).toBe(false);
			run(16);
		}
		expect(visible(LAPTOP)).toBe(false);
	});

	it("忙了很久刚闲下来，先安静一阵再喝茶", () => {
		vi.spyOn(Math, "random").mockReturnValue(0.5);
		const { rerender } = render(<CharacterStage character="fox" state="run" />);
		run(60_000);
		rerender(<CharacterStage character="fox" />);
		let first = 0;
		for (let t = 0; t < 20_000 && !first; t += 100) {
			run(100);
			if (visible(CUP)) first = t;
		}
		expect(first).toBeGreaterThan(9000);
	});

	it("打开时已经做完的不庆祝", () => {
		render(<CharacterStage character="fox" state="done" />);
		run(900);
		expect(visible(PAPER)).toBe(false);
	});

	it("闲着也一直有轻微动作，每秒约 15 帧", () => {
		render(<CharacterStage character="fox" />);
		run(1000);
		const before = stage()?.innerHTML;
		const frames = run(3000);
		expect(stage()?.innerHTML).not.toBe(before);
		expect(frames).toBeGreaterThan(30);
		expect(frames).toBeLessThan(120);
	});

	it("看不见或被叫停时一帧也不画，回来接着动", () => {
		const { rerender } = render(<CharacterStage character="fox" />);
		run(500);
		act(() => seen?.(false));
		run(100);
		expect(run(2000)).toBe(0);
		act(() => seen?.(true));
		expect(run(1000)).toBeGreaterThan(0);
		rerender(<CharacterStage character="fox" paused />);
		run(100);
		expect(run(2000)).toBe(0);
		rerender(<CharacterStage character="fox" />);
		expect(run(1000)).toBeGreaterThan(0);
	});

	it("减少动态效果时只换姿势，不动", () => {
		document.documentElement.dataset.motion = "reduce";
		const { rerender } = render(<CharacterStage character="fox" />);
		run(100);
		const idle = stage()?.innerHTML;
		expect(run(3000)).toBe(0);
		expect(stage()?.innerHTML).toBe(idle);
		rerender(<CharacterStage character="fox" state="run" />);
		expect(visible(LAPTOP)).toBe(true);
	});

	it("换成没有的角色时，替代内容不会被清掉", () => {
		const { rerender, getByText } = render(
			<CharacterStage character="fox" fallback={<div>首字</div>} />,
		);
		run(200);
		rerender(<CharacterStage character="gone" fallback={<div>首字</div>} />);
		expect(getByText("首字")).toBeTruthy();
		expect(run(1000)).toBe(0);
	});

	it("换状态不重建画面", () => {
		const { rerender } = render(<CharacterStage character="fox" />);
		const svg = stage()?.firstElementChild;
		rerender(<CharacterStage character="fox" state="wait" />);
		rerender(<CharacterStage character="fox" state="run" action="read" />);
		expect(stage()?.firstElementChild).toBe(svg);
	});

	it("没有这个角色时放替代内容", () => {
		const { getByText } = render(
			<CharacterStage character="nobody" fallback={<b>首字</b>} />,
		);
		expect(getByText("首字")).toBeTruthy();
	});
});
