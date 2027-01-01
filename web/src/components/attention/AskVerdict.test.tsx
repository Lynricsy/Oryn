/** 批准的按钮：要点两次的，没办成以后再来也得点两次。 */
import { fireEvent, render, screen } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import "../../i18n";
import type { Reply } from "../../lib/ask-view";
import { AskVerdict } from "./AskVerdict";

const approve: Reply = { via: "option", id: "n", option: 0 };
const deny: Reply = { via: "option", id: "n", option: 1 };

afterEach(() => vi.restoreAllMocks());

it.each([
	["删除", "red", 2],
	["普通的", undefined, 1],
] as const)("没办成后再试：%s", (_, twice, presses) => {
	const send = vi.fn();
	let now = 10_000;
	vi.spyOn(performance, "now").mockImplementation(() => now);
	render(
		<AskVerdict
			act={{
				is: "act",
				yes: "删除",
				no: "不删",
				done: "同意删除了",
				denied: "没删",
				approve,
				deny,
				more: [],
				...(twice ? { twice } : {}),
			}}
			busy={null}
			retry={approve}
			send={send}
		/>,
	);
	now += 1000;
	const yes = screen.getByRole("button", { name: /再试一次/ });
	expect(yes.hasAttribute("data-twice")).toBe(twice !== undefined);
	for (let i = 1; i <= presses; i++) {
		expect(send).not.toHaveBeenCalled();
		fireEvent.click(yes);
		now += 1000;
	}
	expect(send).toHaveBeenCalledExactlyOnceWith(approve, "同意删除了");
});
