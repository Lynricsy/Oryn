import { expect, it } from "vitest";
import { fillMissing } from "./old-safari";

const ARRAY = [
	"at",
	"findLast",
	"findLastIndex",
	"toSorted",
	"toReversed",
	"toSpliced",
	"with",
] as const;
const MISSING: [object, string][] = [
	...ARRAY.map((name): [object, string] => [Array.prototype, name]),
	[String.prototype, "at"],
	[Object, "hasOwn"],
];

const list = Object.freeze([3, 1, 20, 1]) as number[];
/** 每个方法挑会走到不同分支的参数；抛错记成错误类型。 */
const results = () =>
	[
		() => [0, -1, -5, 9, 1.9, Number.NaN].map((i) => list.at(i)),
		() => [0, -1, 9].map((i) => "a中b".at(i)),
		() => list.findLast((x) => x === 1),
		() => list.findLast((x) => x > 99),
		() => list.findLastIndex((x, i, all) => x === 1 && all === list && i < 3),
		() => list.findLastIndex((x) => x > 99),
		() => list.toSorted(),
		() => list.toSorted((a, b) => b - a),
		() => list.toReversed(),
		() => list.toSpliced(1, 2),
		() => list.toSpliced(-1, 0, 7, 8),
		() => (list.toSpliced as (start: number) => number[])(1),
		() => list.with(0, 9),
		() => list.with(-1, 9),
		() => list.with(4, 9),
		() => list.with(-5, 9),
		() => Object.hasOwn({ a: undefined }, "a"),
		() => Object.hasOwn({}, "toString"),
	].map((run) => {
		try {
			return run();
		} catch (e) {
			return (e as Error).name;
		}
	});

const natives = MISSING.map(
	([target, name]) =>
		Object.getOwnPropertyDescriptor(target, name) as PropertyDescriptor,
);

it("缺的内置方法补上后与原生结果相同，且不会被 for…in 遍历到", () => {
	const want = results();
	// 测试框架自己也用这些方法：删、补、算、还原一气做完再断言
	for (const [target, name] of MISSING) Reflect.deleteProperty(target, name);
	fillMissing();
	const got = results();
	const keys: string[] = [];
	for (const key in [1]) keys.push(key);
	const filled = MISSING.map(
		([target, name]) => (target as Record<string, unknown>)[name],
	);
	MISSING.forEach(([target, name], i) => {
		Object.defineProperty(target, name, natives[i] as PropertyDescriptor);
	});
	expect(got).toEqual(want);
	expect(keys).toEqual(["0"]);
	for (const [i, value] of filled.entries())
		expect(value).not.toBe(natives[i]?.value);
});

it("引擎自带的不动", () => {
	fillMissing();
	expect(
		MISSING.map(([target, name]) => (target as Record<string, unknown>)[name]),
	).toEqual(natives.map((d) => d.value));
});
