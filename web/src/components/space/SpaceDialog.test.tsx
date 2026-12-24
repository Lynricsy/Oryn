/** 新建 / 编辑 Space：没改过就换页不问；改过、保存进行中、保存失败都仍要问。 */
import { act, fireEvent, render, screen } from "@testing-library/react";
import { MemoryRouter } from "react-router";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import type { Space } from "../../api/space-queries";
import { installEditTracking, needsLeaveConfirm } from "../../lib/leave-page";
import { queryWrapper } from "../../test/query";
import { SpaceDialog } from "./SpaceDialog";

const SPACE = { id: "s1", name: "发版", goal: "按期发版" } as Space;
let off: () => void;
/** 保存请求的应答；不放行就一直在途 */
let finish: (r: Response) => void;

beforeEach(() => {
	off = installEditTracking();
	vi.stubGlobal("fetch", (input: RequestInfo | URL) => {
		const method = input instanceof Request ? input.method : "GET";
		if (method === "GET")
			return Promise.resolve(Response.json({}, { status: 404 }));
		return new Promise<Response>((resolve) => {
			finish = resolve;
		});
	});
});
afterEach(() => {
	off();
	vi.unstubAllGlobals();
});
const show = (space?: Space) => {
	const Query = queryWrapper();
	return render(
		<Query>
			<MemoryRouter>
				<SpaceDialog space={space} onClose={vi.fn()} />
			</MemoryRouter>
		</Query>,
	);
};
const goal = (value: string) =>
	fireEvent.change(screen.getAllByRole("textbox")[1] as Element, {
		target: { value },
	});

it.each([
	["编辑", SPACE],
	["新建", undefined],
] as const)("%s：没改不问，改了要问，改回原样又不问", (_, space) => {
	show(space);
	expect(needsLeaveConfirm()).toBe(false);
	goal("改过的目标");
	expect(needsLeaveConfirm()).toBe(true);
	goal(space?.goal ?? "");
	expect(needsLeaveConfirm()).toBe(false);
});

it("保存进行中、保存失败之后都仍要问", async () => {
	show(SPACE);
	goal("改过的目标");
	fireEvent.click(screen.getByRole("button", { name: "保存" }));
	await act(() => new Promise((r) => setTimeout(r, 10)));
	expect(needsLeaveConfirm()).toBe(true);
	await act(async () => {
		finish(
			Response.json({ code: "internal", message: "失败" }, { status: 500 }),
		);
		await new Promise((r) => setTimeout(r, 10));
	});
	expect(screen.getByText(/失败/)).toBeInTheDocument();
	expect(needsLeaveConfirm()).toBe(true);
});
