/**
 * iOS 15 的 WebKit 没有、首屏就要用到的内置方法（最低支持 iOS 15，见 docs/plan-m52.md）：
 * 15.4 才有 `at`、`findLast`、`findLastIndex`、`Object.hasOwn`，16.0 才有 `toSorted`、`toReversed`、`toSpliced`、`with`。
 * 缺一个首页就停在出错页。已有的不动。由 `main.tsx` 第一个导入，早于用到它们的模块。
 */
function fill(target: object, methods: Record<string, unknown>) {
	for (const [name, value] of Object.entries(methods))
		if (!(name in target))
			Object.defineProperty(target, name, {
				value,
				writable: true,
				configurable: true,
			});
}

/** 内置方法的下标规则：负数从末尾数。 */
function at<T>(this: ArrayLike<T>, index: number): T | undefined {
	const i = Math.trunc(index) || 0;
	return this[i < 0 ? this.length + i : i];
}

type Test<T> = (value: T, index: number, array: T[]) => unknown;

function findLastIndex<T>(this: T[], test: Test<T>): number {
	let i = this.length - 1;
	while (i >= 0 && !test(this[i] as T, i, this)) i--;
	return i;
}

/** 补上缺的；导入本模块即执行，单独导出供测试。 */
export function fillMissing() {
	fill(String.prototype, { at });
	fill(Object, {
		hasOwn: (target: object, key: PropertyKey) =>
			Object.getOwnPropertyDescriptor(Object(target), key) !== undefined,
	});
	fill(Array.prototype, {
		at,
		findLastIndex,
		findLast<T>(this: T[], test: Test<T>): T | undefined {
			return this[findLastIndex.call(this, test as Test<unknown>)];
		},
		toSorted<T>(this: T[], compare?: (a: T, b: T) => number): T[] {
			return [...this].sort(compare);
		},
		toReversed<T>(this: T[]): T[] {
			return [...this].reverse();
		},
		toSpliced<T>(this: T[], ...args: [number, number, ...T[]]): T[] {
			const copy = [...this];
			copy.splice(...args);
			return copy;
		},
		with<T>(this: T[], index: number, value: T): T[] {
			const copy = [...this];
			const i = index < 0 ? copy.length + index : index;
			if (!(i in copy)) throw new RangeError("Invalid index");
			copy[i] = value;
			return copy;
		},
	});
}

fillMissing();
