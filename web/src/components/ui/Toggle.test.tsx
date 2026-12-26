import { act, fireEvent, render, screen } from "@testing-library/react";
import { useState } from "react";
import { expect, it, vi } from "vitest";
import { Toggle } from "./primitives";

/** 两个开关共用一个保存状态（设置页常见） */
function Pair({ save }: { save: (name: string) => Promise<void> }) {
	const [busy, setBusy] = useState(false);
	const change = async (name: string) => {
		setBusy(true);
		await save(name);
		setBusy(false);
	};
	return (
		<>
			{["甲", "乙"].map((name) => (
				<Toggle
					key={name}
					label={name}
					checked={false}
					busy={busy}
					onChange={() => void change(name)}
				/>
			))}
		</>
	);
}

const spinning = () => document.querySelectorAll(".switch[data-busy]").length;

it("保存期间不再触发改动、焦点不丢，只有刚拨的那个转圈", async () => {
	let resolve = () => {};
	const promise = new Promise<void>((r) => {
		resolve = r;
	});
	const save = vi.fn(() => promise);
	render(<Pair save={save} />);
	const [a, b] = screen.getAllByRole("switch") as [HTMLElement, HTMLElement];
	a.focus();
	fireEvent.click(a);
	expect(a).toHaveAttribute("aria-busy", "true");
	expect(document.activeElement).toBe(a);
	expect(a.closest("label")?.querySelector("[data-busy]")).not.toBeNull();
	expect(spinning()).toBe(1);

	fireEvent.click(a);
	fireEvent.click(b);
	expect(save).toHaveBeenCalledTimes(1);

	await act(async () => resolve());
	expect(spinning()).toBe(0);
	fireEvent.click(b);
	expect(save).toHaveBeenLastCalledWith("乙");
});
