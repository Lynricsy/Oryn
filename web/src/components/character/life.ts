/**
 * 一直都在的轻微动作：呼吸、起伏、眨眼、耳朵、尾巴、视线。各走各的节奏，和当前动作无关，换动作时不归零，
 * 所以看不出循环，几个角色也不会同步。
 */
import { ease, mix, PI, random, sin, slotAt } from "./curve";

export interface Life {
	by: number;
	sq: number;
	lean: number;
	hr: number;
	hx: number;
	tail: number;
	/** 0 睁着，1 闭上。 */
	shut: number;
	ear: number;
	/** 0 两只都动，1 左，2 右。 */
	earSide: 0 | 1 | 2;
	lx: number;
	ly: number;
}

export const NO_LIFE: Life = {
	by: 0,
	sq: 1,
	lean: 0,
	hr: 0,
	hx: 0,
	tail: 0,
	shut: 0,
	ear: 0,
	earSide: 0,
	lx: 0,
	ly: 0,
};

const blink = (at: number) => (at > 0 && at < 170 ? sin((at / 170) * PI) : 0);

export function lifeAt(k: number, now: number): Life {
	const s = now / 1000 + k * 17;
	// 呼吸的快慢和深浅都在慢慢变
	const breath = sin(s * 1.62 + 0.9 * sin(s * 0.137 + k));
	// 眨眼：约 2.4 到 6 秒一次，偶尔连眨两下
	const b = slotAt(k + 1, now, 4000, 2400);
	const twice = random(k + 2, b.i) < 0.22 ? blink(b.at - 250) : 0;
	// 耳朵：约 5 到 11 秒抖一下，左右分开
	const e = slotAt(k + 3, now, 7800, 4200);
	const side = random(k + 5, e.i);
	// 视线：大半时间看着前面，隔几秒慢慢移开一会儿再回来
	const g = slotAt(k + 6, now, 3600, 2200);
	const aim = (i: number): readonly [number, number] =>
		random(k + 7, i) < 0.48
			? [0, 0]
			: [(random(k + 8, i) - 0.5) * 3.6, (random(k + 9, i) - 0.6) * 2.2];
	const [ax, ay] = aim(g.i - 1);
	const [bx, by] = aim(g.i);
	const quick = ease(g.at / 420);
	const slow = mix(ax, bx, ease(g.at / 1300));
	return {
		by: (0.95 + 0.25 * sin(s * 0.21 + k * 2)) * (breath + 1),
		sq: 1 + breath * 0.0035,
		lean: 0.42 * sin(s * 0.41 + k) + 0.28 * sin(s * 0.173 + k * 3),
		hr:
			0.85 * sin(s * 0.37 + k * 1.7) +
			0.55 * sin(s * 0.223 + k * 5) +
			slow * 0.42,
		hx: 0.7 * sin(s * 0.29 + k * 2.3) + slow * 0.4,
		tail: 3.2 * sin(s * 1.13 + 0.8 * sin(s * 0.19)) + 1.6 * sin(s * 0.47 + k),
		shut: Math.max(blink(b.at), twice),
		ear:
			e.at < 420
				? -sin((e.at / 420) * PI * 2) * 6 * (0.6 + 0.6 * random(k + 4, e.i))
				: 0,
		earSide: side < 0.4 ? 0 : side < 0.7 ? 1 : 2,
		lx: mix(ax, bx, quick),
		ly: mix(ay, by, quick),
	};
}
