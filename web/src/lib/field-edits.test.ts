/** 表单与服务端值的字段级合并：没动过的跟着服务端走，改过的留着，两边都改算冲突；保存途中又改的不丢。 */
import { act, renderHook } from "@testing-library/react";
import { expect, it } from "vitest";
import { useFieldEdits } from "./field-edits";

interface Form {
	a: string;
	b?: string;
}
const setup = (server: Form) =>
	renderHook((p: Form) => useFieldEdits<Form>(p), { initialProps: server });

it("开始改时服务端没有值、后来别处填上了：算冲突", () => {
	const { result, rerender } = setup({ a: "1" });
	act(() => result.current.set("b", "mine"));
	rerender({ a: "2", b: "theirs" });
	expect(result.current.value).toEqual({ a: "2", b: "mine" });
	expect(result.current.conflicts).toEqual(["b"]);
	// 继续写不会把冲突当成没有
	act(() => result.current.set("b", "mine more"));
	expect(result.current.conflicts).toEqual(["b"]);
});

it("保存途中又改过：保存成功后以刚存下的为起点，不误报冲突", () => {
	const { result, rerender } = setup({ a: "1" });
	act(() => result.current.set("a", "first"));
	const { edits, settle } = result.current;
	act(() => result.current.set("a", "second"));
	act(() => settle(edits, { a: "first" }));
	expect(result.current).toMatchObject({
		value: { a: "second" },
		conflicts: [],
		dirty: true,
	});
	rerender({ a: "first" });
	expect(result.current.conflicts).toEqual([]);
});

it("保存成功、查询还没重取到：先显示保存后的值，不闪回旧值；之后的新值照常跟上", () => {
	const { result, rerender } = setup({ a: "1" });
	act(() => result.current.set("a", " new "));
	act(() => result.current.settle(result.current.edits, { a: "new" }));
	expect(result.current).toMatchObject({ value: { a: "new" }, dirty: false });
	rerender({ a: "new" });
	rerender({ a: "1" });
	expect(result.current.value).toEqual({ a: "1" });
});

it("别处改成了同样的内容：不算没保存，之后别处再改也不提示冲突", () => {
	const { result, rerender } = setup({ a: "1" });
	act(() => result.current.set("a", "x"));
	rerender({ a: "x" });
	expect(result.current.dirty).toBe(false);
	rerender({ a: "y" });
	expect(result.current).toMatchObject({ value: { a: "y" }, conflicts: [] });
});
