import { act, cleanup, render } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { applyReduce } from "../../../lib/motion";
import { CharacterAvatar } from "../CharacterAvatar";
import { CharacterStage } from "../CharacterStage";
import { type CharacterAction, STAGE } from "../format";
import { drawFlat } from "./flat";
import type { LayeredPack, LayerPart, LipShape, Point } from "./format";
import { GlSurface } from "./gl";
import { speak, wish } from "./motion";
import { Puppet } from "./puppet";
import { meshOf, paintScene } from "./scene";
import { Strain } from "./strain";

const PNG = "data:image/png;base64,AAAA";
const at = (x: number, y: number, w: number, h: number): LayerPart => ({
	box: [x, y, w, h],
	img: PNG,
});
const arm = (x: number, over: Partial<LayerPart> = {}): LayerPart => ({
	...at(x - 20, 150, 40, 70),
	pivot: [x, 160],
	tip: [x, 206],
	angle: 90,
	...over,
});
/** 只有必须的部件；身体画到 `bottom`。 */
const pack = (
	parts: Record<string, LayerPart> = {},
	bottom = 226,
): LayeredPack => ({
	v: 2,
	name: "测试",
	rig: {
		neck: [170, 140],
		face: [170, 96],
		eyes: [
			[148, 112],
			[192, 112],
		],
		brows: [
			[148, 84],
			[192, 84],
		],
		mouth: [170, 120],
	},
	order: [
		"body",
		"@armsBack",
		"face",
		"@mouth",
		"@eyes",
		"@brows",
		"tail",
		"hair",
		"@desk",
		"@armsFront",
	],
	parts: {
		body: at(120, 130, 100, bottom - 130),
		face: { ...at(110, 40, 120, 100), on: "head" },
		tail: {
			...at(220, 120, 40, 90),
			bend: { from: [220, 200], to: [250, 120], drive: "tail", lift: -0.4 },
		},
		hair: {
			...at(110, 30, 120, 90),
			on: "head",
			sheet: { y: [50, 120], soft: 0.9 },
		},
		"armL:rest": arm(130),
		"armR:rest": arm(210),
		"mouth:rest": at(162, 117, 16, 6),
		...Object.fromEntries(
			[0, 1].flatMap((i) => [
				[`eye${i}:white`, at(136 + i * 44, 92, 24, 22)],
				[`eye${i}:iris`, at(140 + i * 44, 92, 18, 20)],
				[`eye${i}:lash`, at(134 + i * 44, 88, 28, 26)],
				[`eye${i}:closed`, at(136 + i * 44, 104, 24, 8)],
				[`brow${i}`, at(140 + i * 44, 80, 16, 6)],
			]),
		),
		...parts,
	},
	avatar: { small: `${PNG}small`, head: `${PNG}head` },
});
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
type DrawnPart = [...Point, ...Point, ...number[]];
/** 这一刻画了哪些部件，每个的对角在哪。 */
function sceneOf(puppet: Puppet): Map<string, DrawnPart> {
	const drawn = new Map<string, DrawnPart>();
	paintScene(puppet, (id, warp, quad) => {
		const [x, y, w, h] = puppet.pack.parts[id]?.box ?? [0, 0, 10, 10];
		drawn.set(id, [
			...warp(x, y),
			...warp(x + w, y + h),
			...(quad?.within?.uv(x, y) ?? []),
			quad?.alpha ?? 1,
		]);
	});
	return drawn;
}

afterEach(() => {
	cleanup();
	vi.unstubAllGlobals();
	vi.restoreAllMocks();
	delete document.documentElement.dataset.motion;
});

describe("图层角色的画面", () => {
	it("只有必须的部件时，每个动作的每一刻都画得出来，也不会少了手臂和眼睛", () => {
		for (const action of ACTIONS) {
			const puppet = new Puppet(pack(), 2.4);
			puppet.go(action);
			for (let t = 0; t < 6000; t += 150) {
				puppet.run(150);
				const drawn = sceneOf(puppet);
				expect(
					[...drawn.values()].flat().every(Number.isFinite),
					`${action} ${t}`,
				).toBe(true);
				const has = (...ids: string[]) => ids.some((id) => drawn.has(id));
				expect(has("armL:rest"), `${action} ${t}`).toBe(true);
				expect(has("armR:rest"), `${action} ${t}`).toBe(true);
				expect(has("eye0:white", "eye0:closed"), `${action} ${t}`).toBe(true);
			}
		}
	});

	it("跳起来时身体底边不离开台面；画得够长才跳得高", () => {
		const highest = (bottom: number) => {
			const puppet = new Puppet(pack({}, bottom), 2.4);
			puppet.go("done");
			let min = Number.POSITIVE_INFINITY;
			for (let t = 0; t < 3000; t += 16) {
				puppet.run(16);
				min = Math.min(min, sceneOf(puppet).get("body")?.[3] ?? 0);
			}
			return min;
		};
		// 台面在 206
		expect(highest(209)).toBeGreaterThanOrEqual(206);
		expect(highest(206)).toBeGreaterThanOrEqual(205.9);
		const long = new Puppet(pack(), 2.4);
		long.go("done");
		let jump = 0;
		for (let t = 0; t < 3000; t += 16) {
			long.run(16);
			jump = Math.min(jump, long.value("jump"));
		}
		expect(jump).toBeLessThan(-8);
	});

	it("双手合画的姿势只画一次，替掉两只单独的手臂", () => {
		const puppet = new Puppet(
			pack({
				"arms:cover": {
					...at(100, 120, 140, 70),
					front: true,
					pivot: [170, 190],
					tip: [170, 130],
				},
			}),
			2.4,
		);
		puppet.go("err");
		puppet.run(1500);
		let times = 0;
		const ids: string[] = [];
		paintScene(puppet, (id) => {
			ids.push(id);
			if (id === "arms:cover") times++;
		});
		expect(times).toBe(1);
		expect(ids).not.toContain("armL:rest");
	});

	it("举着的手放回桌上时，手臂在台面以下的部分不翻上来", () => {
		const puppet = new Puppet(
			pack({
				"armL:wave": { ...arm(130), tip: [96, 100], angle: 225 },
				"armR:wave": { ...arm(210), tip: [244, 100], angle: -45 },
			}),
			2.4,
		);
		let highest = Number.POSITIVE_INFINITY;
		let swaps = 0;
		for (const [action, ms] of [
			["stretch", 3600],
			["idle", 600],
			["done", 1500],
			["idle", 600],
			["wait", 1500],
			["idle", 600],
		] as const) {
			puppet.go(action);
			for (let t = 0; t < ms; t += 1000 / 60) {
				puppet.run(1000 / 60);
				if (puppet.arms.L.was === "wave" && puppet.arms.L.k < 1) swaps++;
				paintScene(puppet, (id, warp) => {
					if (id !== "armL:rest" && id !== "armR:rest") return;
					const { box } = puppet.pack.parts[id] as LayerPart;
					for (const x of [box[0], box[0] + box[2]])
						highest = Math.min(highest, warp(x, box[1] + box[3])[1]);
				});
			}
		}
		expect(swaps).toBeGreaterThan(0);
		expect(highest).toBeGreaterThan(STAGE.table);
	});

	it("换手时袖口延展不露出，举起的手先往桌边收，落下后继续移动", () => {
		const puppet = new Puppet(
			pack({
				"armR:wave": { ...arm(210), tip: [235, 100], angle: -45 },
				"handR:free": at(200, 193, 20, 16),
			}),
			1,
		);
		const palm = () => {
			let point: Point | undefined;
			paintScene(puppet, (id, warp) => {
				if (id === "armR:wave") point = warp(235, 100);
				if (id === "handR:free") point = warp(210, 201);
				if (id === "armR:rest" && puppet.arms.R.k < 1) {
					// 网格横跨桌沿的两行之间是线性插值，不能只检查图的底边。
					for (const x of [190, 230]) {
						const top = warp(x, 202.5)[1];
						const bottom = warp(x, 211.25)[1];
						expect(top + (bottom - top) * 0.4).toBeGreaterThanOrEqual(
							STAGE.table,
						);
					}
				}
			});
			if (!point) throw new Error("缺手");
			return point;
		};
		for (const action of ["done", "idle"] as const) {
			puppet.go(action);
			let last = palm();
			for (let i = 0; i < 30; i++) {
				puppet.run(1000 / 60);
				const next = palm();
				const travel = Math.hypot(next[0] - last[0], next[1] - last[1]);
				expect(travel).toBeLessThan(65);
				if (puppet.arms.R.k < 0.9) expect(travel).toBeGreaterThan(0.01);
				last = next;
			}
		}
	});
});

describe("桌面与抬手的交接", () => {
	const actor = pack({
		"handL:free": at(119, 193, 22, 16),
		"handR:free": at(199, 193, 22, 16),
		"armL:wave": arm(130, {
			...at(90, 95, 50, 78),
			front: true,
			tip: [110, 115],
			angle: -600,
		}),
		"armR:wave": arm(210, {
			...at(200, 95, 50, 78),
			front: true,
			tip: [230, 115],
			angle: 780,
		}),
		"arms:hold": {
			...at(115, 112, 110, 64),
			front: true,
			pivot: [170, 167],
			tip: [170, 136],
			reach: {
				near: 24,
				far: 44,
				side: 0.1,
				rim: [15, 118, 0.5],
				cup: [170, 112, 1],
			},
		},
	});

	it.each(["wait", "done", "stretch", "sip"] as const)(
		"%s 起落时，平放长袖在桌沿处的纹理不能被抬到桌面上",
		(action) => {
			const p = new Puppet(actor, 1);
			p.go(action);
			let raised = false;
			let returning = false;
			let highest = Infinity;
			for (let i = 0; i < 195; i++) {
				if (i === 170) p.go("idle");
				p.run(1000 / 30);
				paintScene(p, (id, warp) => {
					if (id === "armR:wave" || id === "arms:hold") raised = true;
					if (id !== "armR:rest" || p.arms.R.k === 1) return;
					if (raised) returning = true;
					const part = actor.parts[id];
					if (!part) throw new Error("缺少平放袖");
					// 实际绘制在两行网格间插值。只检查最底一行会漏掉拉长的袖里。
					const [x, y, w, h] = part.box;
					const [cols, rows] = meshOf(part);
					const step = h / rows;
					const row = (STAGE.table - y) / step;
					const top = y + Math.floor(row) * step;
					for (let col = 0; col <= cols; col++) {
						const u = x + (w * col) / cols;
						const a = warp(u, top)[1];
						const b = warp(u, top + step)[1];
						highest = Math.min(highest, a + (b - a) * (row % 1));
					}
				});
			}
			expect(returning).toBe(true);
			expect(highest).toBeGreaterThanOrEqual(STAGE.table);
		},
	);

	const shoulder: Point = [195, 160];
	const fullSleeves = pack({
		...actor.parts,
		"armR:wave": {
			...at(185, 102, 60, 104),
			front: true,
			pivot: shoulder,
			tip: [222, 104],
			angle: -45,
		},
		"armL:wave": {
			...at(95, 102, 60, 104),
			front: true,
			pivot: [145, 160],
			tip: [118, 104],
			angle: 225,
		},
	});
	const shortSleeves = pack({
		...actor.parts,
		"armL:rest": arm(130, at(110, 150, 40, 58)),
		"armR:rest": arm(210, at(190, 150, 40, 58)),
	});

	it.each([
		["两张图都是垂袖", fullSleeves, false],
		["只有平放图有延展", actor, true],
		["露前臂", shortSleeves, true],
	] as const)(
		"%s：单侧挥手往返沿同一路线，另一手留在桌上",
		(_, model, outer) => {
			const p = new Puppet(model, 1);
			for (const action of ["wait", "idle"] as const) {
				p.go(action);
				for (let i = 0; i < 12; i++) {
					p.run(1000 / 30);
					const { L, R } = p.arms;
					expect(L.now).toBe("rest");
					expect(sceneOf(p).has("handL:free")).toBe(true);
					if (R.k < 1) expect(R.pass?.pose).toBe(outer ? "wave" : undefined);
					// 第 7 帧原路线已到位，外侧路线仍在移动。
					if (i === 6) expect(R.k < 1).toBe(outer);
				}
				expect(sceneOf(p).has("armR:wave")).toBe(action === "wait");
			}
		},
	);

	// 同一夹具在 main 上以 30 fps 量得的上界。用身体变换后的肩点作参照，
	// 排除跳跃和呼吸；横跨肩褶的两端高度差能抓住垂直剪切。
	it.each([
		["wait", 40.081263, 7.855537],
		["stretch", 35.88231, 7.180267],
		["done", 43.375512, 7.848326],
	] as const)("%s 整片垂袖交接时不把肩褶拉到腰带", (action, offset, rise) => {
		const p = new Puppet(fullSleeves, 1);
		p.go(action);
		let maxOffset = 0;
		let maxRise = 0;
		const phases = new Set<string>();
		for (let i = 0; i < 186; i++) {
			if (i === 170) p.go("idle");
			p.run(1000 / 30);
			if (p.arms.R.k === 1) continue;
			let origin: Point | undefined;
			paintScene(p, (id, warp) => {
				if (id === "body") origin = warp(...shoulder);
				if (id !== "armR:wave" || !origin) return;
				phases.add(p.arms.R.now);
				const [x, y] = warp(...shoulder);
				const [, edge] = warp(shoulder[0] + 16, shoulder[1]);
				maxOffset = Math.max(
					maxOffset,
					Math.hypot(x - origin[0], y - origin[1]),
				);
				maxRise = Math.max(maxRise, Math.abs(edge - y));
			});
		}
		expect(phases).toEqual(new Set(["wave", "rest"]));
		expect(maxOffset).toBeLessThanOrEqual(offset);
		expect(maxRise).toBeLessThanOrEqual(rise);
	});

	it("单手挥动与双手捧杯互相打断，不漏手或多画一只手", () => {
		const p = new Puppet(actor, 1);
		for (const action of ["wait", "sip", "wait", "idle", "sip"] as const) {
			p.go(action);
			for (let i = 0; i < 90; i++) {
				p.run(1000 / 120);
				const frame = sceneOf(p);
				const hands =
					Number(frame.has("handL:free")) +
					Number(frame.has("handR:free")) +
					Number(frame.has("armR:wave")) +
					2 * Number(frame.has("arms:hold"));
				expect(hands, `${action} 第 ${i} 帧`).toBe(2);
			}
		}
	});

	it.each([
		["sip", true],
		["sip", false],
		["stretch", true],
		["stretch", false],
		["wait", true],
		["wait", false],
		["done", true],
		["done", false],
	] as const)(
		"%s 起落时手臂不透明，双手不交叉也不跳回桌面（长袖：%s）",
		(action, long) => {
			const p = new Puppet(
				long
					? actor
					: pack({
							...actor.parts,
							"armL:rest": arm(130, at(110, 150, 40, 58)),
							"armR:rest": arm(210, at(190, 150, 40, 58)),
						}),
				1,
			);
			p.go(action);
			let previous: Point[] = [];
			let largest = 0;
			let lowestAlpha = 1;
			let gap = Infinity;
			let raised = false;
			for (let i = 0; i < 186; i++) {
				if (i === 170) p.go("idle");
				p.run(1000 / 30);
				const hands: Point[] = [];
				paintScene(p, (id, warp, quad) => {
					if (!id.startsWith("arm") && !id.startsWith("hand")) return;
					lowestAlpha = Math.min(lowestAlpha, quad?.alpha ?? 1);
					if (id === "arms:hold") hands.push(warp(152, 136), warp(188, 136));
					if (id === "handL:free") hands[0] = warp(130, 201);
					if (id === "handR:free") hands[1] = warp(210, 201);
					if (id === "armL:wave") hands[0] = warp(110, 115);
					if (id === "armR:wave") hands[1] = warp(230, 115);
				});
				const [l, r] = hands;
				if (!l || !r) throw new Error(`第 ${i} 帧缺手`);
				gap = Math.min(gap, r[0] - l[0]);
				raised ||= r[1] < 145;
				for (const [side, [x, y]] of hands.entries()) {
					const last = previous[side];
					if (last)
						largest = Math.max(largest, Math.hypot(x - last[0], y - last[1]));
				}
				previous = hands;
			}
			expect(raised).toBe(true);
			expect(lowestAlpha).toBe(1);
			expect(gap).toBeGreaterThan(action === "sip" ? 24 : 48);
			expect(largest).toBeLessThan(24);
		},
	);
});

describe("伸懒腰后独立手掌落桌", () => {
	it.each([null, "idle", "think"] as const)(
		"换图结束不回抬，打断动作：%s",
		(next) => {
			const p = new Puppet(
				pack({
					"armL:rest": arm(130, { tip: [121, 201] }),
					"armL:wave": arm(130, { tip: [105, 103], angle: 225 }),
					"handL:free": at(111, 193, 20, 16),
				}),
				1,
			);
			p.go("stretch");
			p.run(next === "think" ? 1700 : next === "idle" ? 3200 : 3000);
			if (next) p.go(next);
			let seen = 0;
			let last = 201;
			for (let i = 0; i < 60; i++) {
				p.run(1000 / 60);
				paintScene(p, (id, warp) => {
					if (id !== "handL:free") return;
					const y = warp(121, 201)[1];
					expect(y).toBeGreaterThan(200.9);
					expect(Math.abs(y - last)).toBeLessThan(0.5);
					last = y;
					seen++;
				});
			}
			expect(seen).toBeGreaterThan(50);
			// 落稳后不能把下一次主动抬手也锁在桌上。
			p.go("run");
			p.run(600);
			let height = 0;
			paintScene(p, (id, warp) => {
				if (id === "handL:free") height = 201 - warp(121, 201)[1];
			});
			expect(height).toBeGreaterThan(8);
		},
	);
});

describe("可选的表情和道具", () => {
	const cheeks = { ...at(130, 108, 80, 16), on: "head" } as const;
	const base = pack({ "fx:blush": cheeks, blush: cheeks });
	const face = { ...base, order: [...base.order, "blush", "fx:blush"] };
	function opacity(p: Puppet, name: string) {
		let alpha = 0;
		paintScene(p, (id, _, quad) => {
			if (id === name) alpha = quad?.alpha ?? 1;
		});
		return alpha;
	}

	it("喝完才脸红，被打断后渐退；普通腮红不变", () => {
		const p = new Puppet(face, 1);
		p.go("sip");
		p.run(3200);
		expect(opacity(p, "fx:blush")).toBe(0);
		expect(opacity(p, "blush")).toBe(1);
		p.run(1300);
		expect(opacity(p, "fx:blush")).toBeGreaterThan(0.95);
		p.go("idle");
		p.run(200);
		expect(opacity(p, "fx:blush")).toBeGreaterThan(0.4);
		expect(opacity(p, "fx:blush")).toBeLessThan(0.8);
		p.run(1300);
		expect(opacity(p, "fx:blush")).toBeLessThan(0.01);
	});

	it("静止时睡着比庆祝淡，被点时也会脸红", () => {
		const atRest = (action: CharacterAction) =>
			opacity(Puppet.still(face, action), "fx:blush");
		expect(atRest("idle")).toBe(0);
		expect(atRest("sleep")).toBeCloseTo(0.25);
		expect(atRest("done")).toBeGreaterThan(0.6);
		expect(atRest("poke")).toBeGreaterThan(0.3);
	});

	it("自带渐显电脑时不叠画台面的电脑，分开的手掌能离开桌沿", () => {
		const p = pack({
			"fx:laptop": at(135, 166, 70, 50),
			"handL:free": at(120, 190, 20, 20),
		});
		const puppet = new Puppet({ ...p, order: [...p.order, "fx:laptop"] }, 1);
		puppet.go("run");
		puppet.run(100);
		expect(opacity(puppet, "fx:laptop")).toBeGreaterThan(0);
		expect(opacity(puppet, "fx:laptop")).toBeLessThan(1);
		expect(opacity(puppet, "laptop")).toBe(0);
		puppet.run(900);
		let hand = 0;
		paintScene(puppet, (id, warp) => {
			if (id === "handL:free") hand = 206 - warp(130, 206)[1];
		});
		expect(hand).toBeGreaterThan(8);
	});

	it("双手捂脸时手掌下移，肩膀不跟着掉下去", () => {
		const p = pack({
			"handL:free": at(120, 190, 20, 20),
			"handR:free": at(200, 190, 20, 20),
			"arms:cover": arm(170, { pivot: [170, 206], tip: [170, 120] }),
		});
		const puppet = Puppet.still(p, "err");
		const movement: number[] = [];
		paintScene(puppet, (id, warp) => {
			if (id === "arms:cover")
				movement.push(warp(170, 206)[1], warp(170, 120)[1]);
		});
		expect(movement[0]).toBeCloseTo(206);
		expect(movement[1]).toBeGreaterThan(124);
	});

	it("被点时先挤眼再睁大，不替换平时的闭眼", () => {
		const p = new Puppet(pack({ "eye0:wince": at(135, 104, 24, 8) }), 1);
		p.go("poke");
		p.run(300);
		expect(sceneOf(p).has("eye0:wince")).toBe(true);
		expect(sceneOf(p).has("eye1:closed")).toBe(true);
		p.run(600);
		expect(p.value("lids")).toBeGreaterThan(1);
		p.go("sleep");
		p.run(300);
		expect(sceneOf(p).has("eye0:closed")).toBe(true);
	});
});

describe("捧着杯子喝茶", () => {
	it("没写网格也抬得起来：手和杯子不被拉长，肩膀留在原处", () => {
		const hold = {
			...at(95, 155, 150, 50),
			front: true,
			pivot: [170, 200],
			tip: [170, 160],
			rise: 1.7,
		} as const;
		/** 真正会画到的网格点里，横向 `x` 那一列的顶和底。 */
		const column = (t: number, x: number) => {
			const puppet = new Puppet(pack({ "arms:hold": hold }), 2.4);
			puppet.go("sip");
			puppet.run(t);
			let ends: [number, number] = [0, 0];
			paintScene(puppet, (id, warp) => {
				if (id !== "arms:hold") return;
				const [cols] = meshOf(hold);
				const near = 95 + Math.round(((x - 95) / 150) * cols) * (150 / cols);
				ends = [warp(near, 155)[1], warp(near, 205)[1]];
			});
			return ends;
		};
		const [low] = column(1300, 170);
		const [high, bottom] = column(2700, 170);
		expect(low - high).toBeGreaterThan(25);
		expect(bottom - high).toBeCloseTo(50, 0);
		expect(Math.abs(column(1300, 95)[0] - column(2700, 95)[0])).toBeLessThan(3);
	});
});

describe("正在做的事分得开", () => {
	const DESK: Partial<Record<CharacterAction, string>> = {
		read: "book",
		edit: "laptop",
		shell: "terminal",
		web: "globe",
	};
	const PROPS = Object.values(DESK);
	const onDesk = (puppet: Puppet) => {
		const drawn = sceneOf(puppet);
		return PROPS.filter((id) => drawn.has(id));
	};
	const arms = { "armR:wave": arm(200, { front: true }) };

	it("读、改、跑命令、上网各有各的东西，换一件事就收走上一件", () => {
		const puppet = new Puppet(pack(arms), 1.3);
		for (const action of ["read", "shell", "web", "edit", "read"] as const) {
			puppet.go(action);
			puppet.run(2000);
			expect(onDesk(puppet), action).toEqual([DESK[action]]);
		}
		puppet.go("idle");
		puppet.run(2000);
		expect(onDesk(puppet)).toEqual([]);
	});

	it("减少动态效果时停着的姿势也分得开", () => {
		for (const [action, prop] of Object.entries(DESK)) {
			const puppet = Puppet.still(pack(arms), action as CharacterAction);
			expect(onDesk(puppet), action).toEqual([prop]);
		}
		const call = Puppet.still(pack(arms), "call");
		expect(sceneOf(call).has("plane")).toBe(true);
	});

	it("手扶在书和地球仪前面，东西收下去才松开；敲键盘时在电脑后面", () => {
		const above = (puppet: Puppet, prop: string) => {
			const ids = [...sceneOf(puppet).keys()];
			return ids.indexOf("armL:rest") > ids.indexOf(prop);
		};
		const doing = (action: CharacterAction) => {
			const puppet = new Puppet(pack(arms), 1.3);
			puppet.go(action);
			puppet.run(1200);
			return puppet;
		};
		expect(above(doing("web"), "globe")).toBe(true);
		expect(above(doing("edit"), "laptop")).toBe(false);
		// 没有托腮的手，或手够不到脸：两手扶着屏幕
		expect(above(doing("shell"), "terminal")).toBe(true);
		const reader = doing("read");
		expect(above(reader, "book")).toBe(true);
		reader.go("idle");
		reader.run(30);
		expect(above(reader, "book")).toBe(true);
	});

	it("书还没收下去又换了别的，手也不会先跑到书后面", () => {
		const puppet = new Puppet(pack(), 1.3);
		puppet.go("read");
		puppet.run(1200);
		puppet.go("web");
		puppet.run(30);
		puppet.go("idle");
		puppet.run(20);
		const ids = [...sceneOf(puppet).keys()];
		expect(ids).toContain("book");
		expect(ids.indexOf("armL:rest")).toBeGreaterThan(ids.indexOf("book"));
	});

	it("平时画在身子前面的手臂，闲着时在前面，敲键盘时到电脑后面", () => {
		const own = pack({ "armL:rest": arm(130, { front: true }) });
		const over = (action: CharacterAction, id: string) => {
			const puppet = new Puppet(own, 1.3);
			puppet.go(action);
			puppet.run(1200);
			const ids = [...sceneOf(puppet).keys()];
			return ids.indexOf("armL:rest") > ids.indexOf(id);
		};
		expect(over("idle", "body")).toBe(true);
		expect(over("idle", "hair")).toBe(true);
		expect(over("edit", "laptop")).toBe(false);
	});

	it("纸飞机从手里飞出去：手还没换好时没有，没画过举手的也有", () => {
		const raised: Record<string, LayerPart> = {
			"armR:wave": arm(200, { front: true, tip: [236, 104] }),
		};
		for (const over of [raised, {}]) {
			const own = pack(over);
			const puppet = new Puppet(own, 1.3);
			puppet.go("call");
			const id = "armR:wave" in over ? "armR:wave" : "armR:rest";
			const tip = own.parts[id]?.tip;
			let checked = 0;
			for (let t = 0; t < 700; t += 20) {
				puppet.run(20);
				let hand: readonly number[] | undefined;
				let plane: readonly number[] | undefined;
				paintScene(puppet, (part, warp) => {
					if (part === id && tip) hand = warp(tip[0], tip[1]);
					if (part === "plane") plane = warp(0, 0);
				});
				if (!plane) continue;
				checked++;
				expect(hand).toBeDefined();
				const [x = 0, y = 0] = hand ?? [];
				const [px = 0, py = 0] = plane;
				expect(Math.hypot(px - x, py - y)).toBeLessThan(6);
			}
			expect(checked).toBeGreaterThan(5);
		}
	});

	it("跑命令时手够得到脸才托腮", () => {
		const armOf = (tip: readonly [number, number]) => {
			const puppet = new Puppet(
				pack({ "armR:think": arm(200, { front: true, tip }) }),
				1.3,
			);
			puppet.go("shell");
			puppet.run(1200);
			return puppet.arms.R.now;
		};
		const [x, y] = pack().rig.mouth;
		expect(armOf([x + 10, y + 10])).toBe("think");
		expect(armOf([x + 24, y + 23])).toBe("rest");
	});
});

describe("唇线", () => {
	const lip = (corner: number, low: number): LipShape => ({
		up: [corner, 0, 4, 0, 2, 0, 0],
		lo: [4, low, 2, low, low],
		mid: [0, 0, 0],
		tongue: [0, 0, 0],
		w: 0.8,
		line: "#402020",
		deep: "#802020",
		red: "#c04040",
		pink: "#f08080",
	});
	const talking = (parts: Record<string, LayerPart> = {}): LayeredPack => ({
		...pack({ "mouth:open": at(160, 112, 20, 16), ...parts }),
		mouth: { rest: lip(6, 0), open: lip(7, 6), yawn: lip(4, 8) },
	});

	it("配了被点笑眼时先睁眼轻惊再笑，连点不会重置笑眼或挤扁脸", () => {
		const face = talking({
			"eye0:poke": at(136, 94, 24, 14),
			"eye1:poke": at(180, 94, 24, 14),
		});
		const p = new Puppet(face, 1);
		p.go("poke");
		p.run(150);
		expect(sceneOf(p).has("eye0:iris")).toBe(true);
		expect(p.value("lids")).toBeGreaterThan(1);
		expect(Math.abs(p.value("squash"))).toBeLessThan(0.02);
		p.go("poke");
		p.run(110);
		expect(sceneOf(p).has("eye0:poke")).toBe(true);
		p.run(120);
		expect(sceneOf(p).has("eye1:poke")).toBe(true);
		expect(p.mouth).toBe("open");
		p.go("poke");
		p.run(50);
		expect(sceneOf(p).has("eye0:poke")).toBe(true);
		p.run(540);
		expect(sceneOf(p).has("eye0:iris")).toBe(true);
		expect(p.mouth).toBe("open");
		p.go("idle");
		p.run(500);
		expect(p.mouth).toBe("rest");
	});

	it("点按进出笑眼都有半闭帧，只画一套眼线", () => {
		const p = new Puppet(
			pack({
				"eye0:poke": at(136, 94, 24, 14),
				"eye1:poke": at(180, 94, 24, 14),
			}),
			1,
		);
		p.go("poke");
		let smiled = false;
		const half = new Set<string>();
		for (let i = 0; i < 30; i++) {
			p.run(1000 / 30);
			const frame = sceneOf(p);
			const smile = frame.has("eye0:poke");
			const white = frame.get("eye0:white");
			expect(frame.has("eye0:closed")).toBe(false);
			expect(frame.has("eye0:lash")).toBe(!smile);
			expect(!!white).toBe(!smile);
			if (smile) smiled = true;
			if (white && white[3] - white[1] < 16) half.add(smiled ? "睁开" : "合上");
		}
		expect(half).toEqual(new Set(["合上", "睁开"]));
		const open = sceneOf(p).get("eye0:white");
		expect(open && open[3] - open[1]).toBeGreaterThan(20);
	});

	it("被点的唇线不借用出错的撇嘴，只有一侧笑眼仍沿用原反应", () => {
		const parts = {
			"eye0:poke": at(136, 94, 24, 14),
			"eye1:poke": at(180, 94, 24, 14),
		};
		const p = wish("poke", 140, 140, 1, true, parts);
		expect(speak(p, "poke", 140, parts).o).toBeGreaterThan(0);
		expect(speak(p, "poke", 140, parts).sad).toBeUndefined();
		expect(speak(p, "poke", 380, parts).open).toBeGreaterThan(0.5);
		expect(speak(p, "poke", 830, parts).open).toBeGreaterThan(0.8);
		expect(speak(p, "err", 140, parts).sad).toBeGreaterThan(0.8);
		expect(speak(p, "poke", 140, { "eye0:poke": parts["eye0:poke"] }).sad).toBe(
			1,
		);
	});

	it("有唇线时只画一张嘴，不再换嘴的图", () => {
		const puppet = new Puppet(talking(), 1);
		for (const action of ["done", "err", "sip", "idle"] as const) {
			puppet.go(action);
			for (let t = 0; t < 900; t += 100) {
				puppet.run(100);
				const drawn: string[] = [];
				paintScene(puppet, (id) => {
					if (id.includes("mouth")) drawn.push(id);
				});
				expect(drawn).toEqual(["@mouth"]);
			}
		}
	});

	it("带渐显电脑的角色抬头时渐渐张嘴，原有角色仍沿用原来的节奏", () => {
		const parts = { "fx:laptop": at(135, 166, 70, 50) };
		const p = wish("run", 4400, 4400, 1);
		expect(speak(p, "run", 4400, parts).o).toBeCloseTo(0.5);
		expect(speak(p, "run", 4400).o).toBe(1);
	});

	it("伸懒腰时嘴收好了才睁眼", () => {
		for (let t = 1000; t < 3600; t += 20) {
			const p = wish("stretch", t, t, 1);
			const mix = speak(p, "stretch", t);
			if (p.eye === "open")
				expect(Math.max(mix.o ?? 0, mix.yawn ?? 0)).toBeLessThan(0.1);
		}
	});

	it("喝茶时杯沿贴到嘴上，头歪着也一样", () => {
		const rimTop = 150;
		const hold: LayerPart = {
			...at(110, 140, 120, 66),
			pivot: [170, 200],
			tip: [170, 165],
			front: true,
			reach: {
				near: 24,
				far: 52,
				side: 0.3,
				rim: [15, 158, 0],
				cup: [170, rimTop, 1],
			},
		};
		for (const seed of [1, 2, 3, 4]) {
			const puppet = new Puppet(talking({ "arms:hold": hold }), seed);
			puppet.go("sip");
			puppet.run(2600);
			let cup: Point = [0, 0];
			let mouth: Point = [0, 0];
			paintScene(puppet, (id, warp) => {
				if (id === "arms:hold") cup = warp(170, rimTop);
				if (id === "@mouth") mouth = warp(0, 1);
			});
			expect(Math.hypot(cup[0] - mouth[0], cup[1] - mouth[1])).toBeLessThan(2);
		}
	});
});

describe("点按时的耳形", () => {
	const ear = (right: boolean): LayerPart => ({
		...at(right ? 180 : 100, 0, 60, 75),
		on: "head",
		bend: {
			from: [right ? 190 : 150, 65],
			to: [right ? 230 : 110, 3],
			drive: right ? "earR" : "earL",
			gain: right ? 0.8 : -0.8,
			k: 190,
			z: 0.26,
		},
	});
	const base = pack({
		left: ear(false),
		right: ear(true),
		"eye0:poke": at(136, 94, 24, 14),
		"eye1:poke": at(180, 94, 24, 14),
	});
	const face = { ...base, order: ["left", "right", ...base.order] };

	// 以耳根、耳尖连线为基准，量中点偏离直线多远；整只耳朵转动不算弯曲。
	function ears(p: Puppet) {
		const tips: Point[] = [];
		let bend = 0;
		paintScene(p, (id, warp) => {
			if (id !== "left" && id !== "right") return;
			const axis = p.pack.parts[id]?.bend;
			if (!axis) throw new Error(id);
			const { from, to } = axis;
			const a = warp(...from);
			const b = warp(...to);
			const m = warp((from[0] + to[0]) / 2, (from[1] + to[1]) / 2);
			tips.push(b);
			bend = Math.max(
				bend,
				Math.hypot(m[0] - (a[0] + b[0]) / 2, m[1] - (a[1] + b[1]) / 2),
			);
		});
		expect(tips).toHaveLength(2);
		return { tips, bend };
	}

	const frame = 1000 / 60;
	function clickFrom(action: CharacterAction) {
		const p = new Puppet(face, 1);
		p.go(action);
		p.run(4000);
		p.go("poke");
		return p;
	}
	function switchFrame(p: Puppet, next: CharacterAction) {
		const before = ears(p).tips;
		p.go(next);
		p.run(frame);
		for (const [i, [x, y]] of ears(p).tips.entries()) {
			const prev = before[i];
			if (!prev) throw new Error("缺少切换前的耳尖");
			const [x0, y0] = prev;
			expect(Math.hypot(x - x0, y - y0)).toBeLessThan(3);
		}
	}

	it.each(["run", "done", "sleep", "err"] as const)(
		"笑到一半被 %s 打断时，耳尖不跳回摆动中的位置",
		(next) => {
			const p = clickFrom("sleep");
			p.run(450);
			expect(p.eye).toBe("poke");
			switchFrame(p, next);
			p.run(900);
			if (next === "err") expect(ears(p).bend).toBeGreaterThan(2);
		},
	);

	it.each(["idle", "run", "sleep"] as const)(
		"从 %s 被点到笑完，耳朵保持三角形，交还时不跳帧",
		(action) => {
			const p = clickFrom(action);
			let smiles = 0;
			for (let i = 0; i < 66; i++) {
				p.run(frame);
				if (p.eye !== "poke") continue;
				smiles++;
				const { tips, bend } = ears(p);
				expect(bend).toBeLessThan(1);
				const [left, right] = tips;
				if (!left || !right) throw new Error("缺少耳尖");
				expect(right[0] - left[0]).toBeGreaterThan(110);
			}
			expect(smiles).toBeGreaterThan(20);
			switchFrame(p, action === "sleep" ? "idle" : action);
		},
	);

	it("六连点和收尾时再点，耳尖不跳，笑眼重新出现时仍不弯", () => {
		const p = clickFrom("sleep");
		// 轻惊时头和耳朵正在一起抬起。第二次点击应被忽略，相邻两帧都要和单击完全相同。
		const single = clickFrom("sleep");
		p.run(100);
		single.run(100);
		expect(ears(p)).toEqual(ears(single));
		p.go("poke");
		p.run(frame);
		single.run(frame);
		expect(ears(p)).toEqual(ears(single));
		for (const elapsed of [150, 125, 200, 300, 625]) {
			p.run(elapsed);
			switchFrame(p, "poke");
			if (p.eye === "poke") expect(ears(p).bend).toBeLessThan(1);
		}
		p.run(400);
		expect(p.eye).toBe("poke");
		expect(ears(p).bend).toBeLessThan(1);
	});

	it("减少动态效果仍停在笑眼姿势，耳朵沿用原来的静态收耳", () => {
		const still = Puppet.still(face, "poke");
		expect(still.eye).toBe("poke");
		expect(still.value("earL")).toBeLessThan(-10);
		expect(still.value("earR")).toBeLessThan(-10);
		expect(ears(still).bend).toBeGreaterThan(1);
	});

	it("旧挤眼仍收耳，其他动作不因配了笑眼而改变耳朵", () => {
		const old = pack({ "eye0:poke": at(136, 94, 24, 14) });
		const wince = wish("poke", 100, 100, 1, true, old.parts);
		expect(wince.earL).toBeLessThan(-10);
		expect(wince.earR).toBeLessThan(-10);
		for (const action of ACTIONS) {
			if (action === "poke") continue;
			const a = wish(action, 500, 500, 1, true, face.parts);
			const b = wish(action, 500, 500, 1, true, old.parts);
			expect([a.earL, a.earR], action).toEqual([b.earL, b.earR]);
		}
	});
});

describe("打盹和闭眼", () => {
	it("睡着时下巴仍在领口附近，整段呼吸都不遮住上身", () => {
		const p = new Puppet(pack(), 1);
		p.go("sleep");
		let lowest = 0;
		let highest = Infinity;
		let calmFrames = 0;
		for (let i = 0; i < 420; i++) {
			p.run(1000 / 60);
			if (!p.lively) calmFrames++;
			paintScene(p, (id, warp) => {
				if (id !== "face") return;
				const chin = warp(170, 140);
				const forehead = warp(170, 40);
				const height = Math.hypot(chin[0] - forehead[0], chin[1] - forehead[1]);
				expect(Math.abs(height - 100)).toBeLessThan(1);
				if (i >= 60) highest = Math.min(highest, chin[1]);
				lowest = Math.max(lowest, chin[1]);
			});
		}
		expect(lowest).toBeLessThan(150);
		expect(highest).toBeGreaterThan(140);
		expect(lowest).toBeGreaterThan(highest);
		// 偶尔动耳朵可以加帧，闭着眼本身不能一直触发高帧率。
		expect(calmFrames).toBeGreaterThan(300);
	});

	it.each(["sleep", "stretch"] as const)(
		"%s 从睁眼到闭眼再醒来，眼白逐渐收起和展开",
		(action) => {
			const p = new Puppet(pack(), 1);
			p.go(action);
			let closing = false;
			let opening = false;
			for (let i = 0; i < 90; i++) {
				if (i === 65) p.go("idle");
				p.run(1000 / 60);
				const frame = sceneOf(p);
				const white = frame.get("eye0:white");
				if (white && white[3] - white[1] < 17) {
					if (i < 65) closing = true;
					else opening = true;
				}
				if (i === 64) {
					expect(frame.has("eye0:closed")).toBe(true);
					expect(frame.has("eye0:iris")).toBe(false);
				}
			}
			expect(closing).toBe(true);
			expect(opening).toBe(true);
			expect(sceneOf(p).has("eye0:white")).toBe(true);
		},
	);

	it("眨眼时眼白在闭眼线附近合拢，闭眼前后不跳向下眼睑", () => {
		const p = new Puppet(pack({ "eye0:closed": at(136, 97, 24, 10) }), 1);
		let blended = false;
		for (let i = 0; i < 420 && !blended; i++) {
			p.run(1000 / 60);
			const frame = sceneOf(p);
			const white = frame.get("eye0:white");
			const shut = frame.get("eye0:closed");
			if (white && shut) {
				blended = true;
				expect(
					Math.abs((white[1] + white[3] - shut[1] - shut[3]) / 2),
				).toBeLessThan(3);
				expect(shut.at(-1)).toBeGreaterThan(0);
				expect(shut.at(-1)).toBeLessThan(1);
			}
		}
		expect(blended).toBe(true);
	});
});

describe("静止的姿势", () => {
	it("睁着眼的姿势不会停在眨眼的半道上", () => {
		for (const action of ACTIONS) {
			const puppet = Puppet.still(pack(), action);
			if (puppet.eye === "open") expect(puppet.value("lids"), action).toBe(1);
		}
	});
});

describe("带不带得动", () => {
	let now = 0;
	/** `cast` 个角色轮着报，各自 `took` 毫秒一帧。 */
	const feed = (s: Strain, ms: number, took: number, spent = 1, cast = 1) => {
		for (const end = now + ms; now < end; ) {
			now += took;
			for (let i = 0; i < cast; i++) s.add(now, spent, s.level ? 64 : 32, took);
		}
	};
	it("刚打开时卡三秒不降；一直慢先减半再停住", () => {
		const s = new Strain();
		feed(s, 3_000, 200);
		feed(s, 3_000, 32);
		expect(s.level).toBe(0);
		feed(s, 5_000, 200);
		expect(s.level).toBe(1);
		feed(s, 10_000, 200);
		expect(s.level).toBe(2);
	});
	it("减半后缓过来了就恢复", () => {
		const s = new Strain();
		feed(s, 5_000, 200);
		feed(s, 12_000, 64);
		expect(s.level).toBe(0);
	});
	it("帧没晚到但每帧画得太久，也算吃力", () => {
		const s = new Strain();
		feed(s, 5_000, 32, 20);
		expect(s.level).toBe(1);
	});
	it("几个角色加起来才吃力，也算得出", () => {
		const s = new Strain();
		feed(s, 5_000, 32, 5, 1);
		expect(s.level).toBe(0);
		feed(s, 5_000, 32, 5, 4);
		expect(s.level).toBe(1);
	});
	it("停了很久再动，不把停的时间算进去", () => {
		const s = new Strain();
		for (let i = 0; i < 6; i++) {
			feed(s, 1_500, 200);
			now += 60_000;
		}
		expect(s.level).toBe(0);
	});
});

describe("图层角色的组件", () => {
	let load: () => Promise<void>;
	const drawImage = vi.fn();
	beforeEach(() => {
		load = () => Promise.resolve();
		drawImage.mockClear();
		vi.stubGlobal(
			"Image",
			class {
				src = "";
				naturalWidth = 10;
				naturalHeight = 10;
				decode() {
					return load();
				}
			},
		);
		vi.stubGlobal("requestAnimationFrame", () => 1);
		const context = new Proxy(
			{ drawImage },
			{ get: (o, k) => (k in o ? o[k as "drawImage"] : () => {}) },
		);
		vi.spyOn(HTMLCanvasElement.prototype, "getContext").mockImplementation(((
			kind: string,
		) => (kind === "2d" ? context : null)) as never);
		document.documentElement.dataset.motion = "full";
	});
	const settle = () => act(() => new Promise((r) => setTimeout(r, 0)));

	it("没有 WebGL 时停在姿势上：换状态会重画，平时不动", async () => {
		const p = pack();
		const { rerender } = render(<CharacterStage character={p} fallback="退" />);
		await settle();
		expect(drawImage).toHaveBeenCalled();
		const idle = drawImage.mock.calls.length;
		await settle();
		expect(drawImage.mock.calls.length).toBe(idle);
		rerender(<CharacterStage character={p} state="err" fallback="退" />);
		expect(drawImage.mock.calls.length).toBeGreaterThan(idle);
		expect(document.body.textContent).toBe("");
	});

	it("普通画布按睡姿的深浅叠加腮红", () => {
		const base = pack({ "fx:blush": { ...at(125, 105, 90, 20), on: "head" } });
		const p = { ...base, order: [...base.order, "fx:blush"] };
		const target = document.createElement("canvas").getContext("2d");
		if (!target) throw new Error("画布不可用");
		Object.defineProperty(target, "canvas", {
			value: { width: 340, height: 246 },
		});
		const image = new Image();
		const opacity: number[] = [];
		drawImage.mockImplementationOnce(() => opacity.push(target.globalAlpha));
		const asleep = Puppet.still(p, "sleep");
		drawFlat(target, p, new Map([["fx:blush", image]]), (paint) =>
			paintScene(asleep, paint),
		);
		expect(opacity).toHaveLength(1);
		expect(opacity[0]).toBeCloseTo(0.25);
	});

	it("分格画的部件，相邻两格在屏幕上重叠一个像素以上，不露出网格线", () => {
		const width = 254; // 对话卡片里、1 倍屏的大小
		const p = {
			...pack(),
			parts: { body: { box: [0, 0, 80, 80], svg: "", mesh: [4, 4] } },
		} as unknown as LayeredPack;
		const image = { naturalWidth: 80, naturalHeight: 80 } as HTMLImageElement;
		const target = document
			.createElement("canvas")
			.getContext("2d") as CanvasRenderingContext2D;
		Object.defineProperty(target, "canvas", { value: { width, height: 184 } });
		drawFlat(target, p, new Map([["body", image]]), (paint) =>
			paint("body", (x, y) => [x, y]),
		);
		const cells = drawImage.mock.calls.map(
			(c) => [c[7], c[8]] as unknown as [number, number],
		);
		expect(cells).toHaveLength(16);
		const scale = width / 340;
		const [wide = 0, high = 0] = cells[0] ?? [];
		expect((wide - 20) * scale).toBeGreaterThan(1);
		expect((high - 20) * scale).toBeGreaterThan(1);
		expect(cells[15]).toEqual([20, 20]);
	});

	it("加载期间关掉减少动态效果，加载好后仍做该做的动作", async () => {
		applyReduce("reduce", "full");
		const waiting: (() => void)[] = [];
		const p = pack();
		load = () => new Promise((ok) => waiting.push(ok));
		const seen: string[] = [];
		vi.spyOn(Puppet.prototype, "go").mockImplementation(function (
			this: Puppet,
			action,
		) {
			seen.push(action);
			this.action = action;
		});
		vi.spyOn(GlSurface, "get").mockReturnValue({
			lost: false,
			keep() {},
			drop() {},
			draw() {},
		} as unknown as GlSurface);
		render(<CharacterStage character={p} state="run" fallback="退" />);
		act(() => applyReduce("full", "full"));
		for (const ok of waiting) ok();
		await settle();
		expect(seen.at(-1)).toBe("run");
	});

	it("一次没取到，换个角色还能再试", async () => {
		load = () => Promise.reject(new Error("断网"));
		render(<CharacterStage character={pack()} fallback="退" />);
		await settle();
		cleanup();
		load = () => Promise.resolve();
		render(<CharacterStage character={pack()} fallback="退" />);
		await settle();
		expect(document.body.textContent).toBe("");
	});

	it("图片取不到，或不是本包内的，换成外面给的头像", async () => {
		load = () => Promise.reject(new Error("坏图"));
		render(<CharacterStage character={pack()} fallback="退" />);
		await settle();
		expect(document.body.textContent).toBe("退");
		cleanup();
		load = () => Promise.resolve();
		const outside = { ...at(0, 0, 9, 9), img: "https://example.com/a.webp" };
		render(
			<CharacterStage character={pack({ face: outside })} fallback="退" />,
		);
		await settle();
		expect(document.body.textContent).toBe("退");
	});

	it("小头像 32 像素以内用图标，再大用头部特写，缺一个用另一个", () => {
		const src = (size: number, avatar: LayeredPack["avatar"]) => {
			const { container } = render(
				<CharacterAvatar character={{ ...pack(), avatar }} size={size} />,
			);
			return container.querySelector("img")?.getAttribute("src");
		};
		const small = `${PNG}s`;
		const head = `${PNG}h`;
		expect(src(24, { small, head })).toBe(small);
		expect(src(48, { small, head })).toBe(head);
		expect(src(24, { head })).toBe(head);
		expect(src(48, { small })).toBe(small);
		expect(src(24, { small: "https://example.com/a.png", head })).toBe(head);
	});
});
