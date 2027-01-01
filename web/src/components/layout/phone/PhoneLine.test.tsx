/** 手机线程行图标角上的状态：空闲不标，没推送的要看得见。 */
import { cleanup, render, screen } from "@testing-library/react";
import { afterEach, expect, it } from "vitest";
import type { Thread, ThreadState } from "../../../api/client";
import "../../../i18n";
import { threads } from "../../../mock/fixtures";
import { Corner } from "./PhoneLine";

afterEach(cleanup);

const thread = (work?: Thread["workState"]): Thread => {
	const { workState: _, linkedRepos: __, ...rest } = threads[0] as Thread;
	return { ...rest, ...(work ? { workState: work } : {}) };
};
const show = (state: ThreadState, work?: Thread["workState"]) =>
	render(<Corner state={state} thread={thread(work)} />);

it("空闲、都推送了：不标", () => {
	show("idle", { state: "pushed", uncommitted: 0, sampledAt: 0 });
	expect(screen.queryByRole("img")).toBeNull();
});

it("空闲但有提交没推送：上传图标，写明几个", () => {
	show("idle", {
		state: "unpushed",
		unpushed: 3,
		uncommitted: 2,
		sampledAt: 0,
	});
	const mark = screen.getByRole("img");
	expect(mark.dataset.work).toBe("push");
	expect(mark.getAttribute("aria-label")).toContain("3");
});

it("在等你回答时不被没推送盖掉", () => {
	show("awaiting_input", {
		state: "unpushed",
		unpushed: 3,
		uncommitted: 0,
		sampledAt: 0,
	});
	expect(screen.getByRole("img").dataset.st).toBe("awaiting_input");
});
