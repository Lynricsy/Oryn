/**
 * mermaid 依赖里直接调用、旧 Safari 没有的两个接口，在加载 mermaid 之前补上（构建只降语法，不补接口）：
 * - `URL.canParse`（Safari 17）：带链接的流程图、甘特图经 `@braintree/sanitize-url` 调用；
 * - `Object.groupBy`（Safari 17.4）：用例图（`usecase-beta`）的解析器调用。
 * 缺了它们，用到的那张图画不出来。原生有的不动。
 */
if (typeof URL.canParse !== "function")
	URL.canParse = (url, base) => {
		try {
			return Boolean(new URL(url, base));
		} catch {
			return false;
		}
	};

// tsconfig 的 lib 是 ES2023，没有 Object.groupBy 的类型
const object = Object as unknown as {
	groupBy?: (
		items: Iterable<unknown>,
		keyOf: (item: unknown, index: number) => PropertyKey,
	) => Partial<Record<PropertyKey, unknown[]>>;
};
if (typeof object.groupBy !== "function")
	object.groupBy = (items, keyOf) => {
		const groups: Partial<Record<PropertyKey, unknown[]>> = Object.create(null);
		let index = 0;
		for (const item of items) {
			const key = keyOf(item, index++);
			const group = groups[key];
			if (group) group.push(item);
			else groups[key] = [item];
		}
		return groups;
	};
