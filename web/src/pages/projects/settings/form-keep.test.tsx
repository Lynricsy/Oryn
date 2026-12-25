/**
 * 项目设置里写到一半的内容不丢（字段级合并，`lib/field-edits.ts`）：别处的修改只更新没动过的字段；保存只写改过的字段；
 * 同一字段两边都改时先请主人选；保存途中继续写的字、切换布局时的表单都留着。
 */
import {
	act,
	fireEvent,
	screen,
	waitFor,
	within,
} from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { Project } from "../../../api/client";
import i18n from "../../../i18n";
import { hasRegisteredUnsaved } from "../../../lib/leave-page";
import { kit, mount, ORYN, resetKit } from "../projects-test-kit";

const page = (tab: string) => `/projects/${ORYN.id}/settings/${tab}`;
const setup = () => screen.findByLabelText<HTMLTextAreaElement>(/^setup 脚本/);
const resume = () => screen.getByLabelText<HTMLTextAreaElement>(/^resume 脚本/);
const save = () =>
	screen.getAllByRole("button", { name: "保存" })[0] as HTMLElement;
const type = (el: HTMLElement, value: string) =>
	fireEvent.change(el, { target: { value } });
const conflicts = () => screen.queryAllByRole("alert");
const pick = (k: "keepMine" | "takeTheirs") =>
	fireEvent.click(
		screen.getByRole("button", { name: i18n.t(`fieldConflict.${k}`) }),
	);
const server = () => kit.projects.find((p) => p.id === ORYN.id) as Project;
/** 别处（另一台设备、另一个标签页）改了项目；本页还不知道。 */
const elsewhere = (patch: Partial<Project>) => {
	kit.projects = kit.projects.map((p) =>
		p.id === ORYN.id ? { ...p, ...patch, updatedAt: p.updatedAt + 1 } : p,
	);
};

let width: number;
beforeEach(() => {
	resetKit();
	width = window.innerWidth;
	window.innerWidth = 1280;
});
afterEach(() => {
	window.innerWidth = width;
	vi.unstubAllGlobals();
});

it("关掉「保存没推送的代码」：只提交这一个字段，写明已有的怎么处理", async () => {
	mount(page("environment"));
	const toggle = await screen.findByRole("switch", {
		name: "保存没推送的代码",
	});
	expect(toggle).toBeChecked();
	expect(screen.getByTestId("keep-unpushed")).toHaveTextContent(
		"已有的保留到你删除",
	);
	fireEvent.click(toggle);
	fireEvent.click(save());
	await waitFor(() => expect(server().keepUnpushed).toBe(false));
	expect(kit.writes.at(-1)?.body).toEqual({
		keepUnpushed: false,
		ifUpdatedAt: 1,
	});
});

describe("别处改了项目", () => {
	it("写到一半的脚本留着，没动过的字段更新成新值；保存不把旧值写回去", async () => {
		const { refetch } = mount(page("environment"));
		type(await setup(), "make deps");
		elsewhere({ resumeScript: "make warm", description: "别处写的" });
		await act(refetch);
		expect(await setup()).toHaveValue("make deps");
		expect(resume()).toHaveValue("make warm");
		expect(conflicts()).toHaveLength(0);
		fireEvent.click(save());
		await waitFor(() => expect(server().setupScript).toBe("make deps"));
		expect(server()).toMatchObject({
			resumeScript: "make warm",
			description: "别处写的",
		});
	});

	it("本页还没收到：保存时才发现，改的不是同一字段就合并后保存", async () => {
		mount(page("environment"));
		type(await setup(), "make deps");
		elsewhere({ resumeScript: "make warm" });
		fireEvent.click(save());
		await waitFor(() => expect(server().setupScript).toBe("make deps"));
		expect(server().resumeScript).toBe("make warm");
		await waitFor(() => expect(resume()).toHaveValue("make warm"));
		expect(hasRegisteredUnsaved()).toBe(false);
	});

	it("同一字段两边都改：保存不盖掉别处的，列出别处的内容；保留自己的才写入", async () => {
		mount(page("environment"));
		type(await setup(), "mine");
		elsewhere({ setupScript: "theirs" });
		fireEvent.click(save());
		await waitFor(() => expect(conflicts()).toHaveLength(1));
		expect(conflicts()[0]).toHaveTextContent("theirs");
		expect(server().setupScript).toBe("theirs");
		expect(await setup()).toHaveValue("mine");
		expect(save()).toBeDisabled();
		pick("keepMine");
		expect(conflicts()).toHaveLength(0);
		fireEvent.click(save());
		await waitFor(() => expect(server().setupScript).toBe("mine"));
	});

	it("同一字段两边都改：选用别处的，表单换成它，不再算没保存", async () => {
		const { refetch } = mount(page("overview"));
		type(await screen.findByLabelText(/^描述/), "我写的");
		elsewhere({ description: "别处写的" });
		await act(refetch);
		await waitFor(() => expect(conflicts()).toHaveLength(1));
		pick("takeTheirs");
		expect(screen.getByLabelText(/^描述/)).toHaveValue("别处写的");
		expect(hasRegisteredUnsaved()).toBe(false);
	});

	it("提交者名字与邮箱一起算：只改了名字，别处改了邮箱也提示", async () => {
		kit.projects = kit.projects.map((p) =>
			p.id === ORYN.id
				? { ...p, gitAuthorName: "A", gitAuthorEmail: "a@x" }
				: p,
		);
		const { refetch } = mount(page("overview"));
		type(await screen.findByLabelText("提交者名字（覆盖）"), "B");
		elsewhere({ gitAuthorEmail: "c@x" });
		await act(refetch);
		await waitFor(() => expect(conflicts()).toHaveLength(1));
		expect(conflicts()[0]).toHaveTextContent("c@x");
	});

	it("改回原样就不算改过，照常跟着别处的值走", async () => {
		const { refetch } = mount(page("environment"));
		type(await setup(), "x");
		type(await setup(), "");
		elsewhere({ setupScript: "theirs" });
		await act(refetch);
		await waitFor(async () => expect(await setup()).toHaveValue("theirs"));
	});

	it("门禁：没存的检查命令留着，保存时带上别处改的开关", async () => {
		kit.projects = kit.projects.map((p) =>
			p.id === ORYN.id
				? {
						...p,
						github: {
							repoId: 1,
							fullName: "x/oryn",
							bound: true,
							listen: { reviews: false, comments: false, ci: false },
						},
						githubGates: { push: false, pr: false, prHeadings: ["修复"] },
					}
				: p,
		);
		const { refetch } = mount(page("github"));
		const gates = within(await screen.findByTestId("project-gates"));
		const check = gates.getByLabelText(
			new RegExp(`^${i18n.t("github.gates.checkCmd")}`),
		);
		type(check, "make check");
		elsewhere({ githubGates: { push: true, pr: false, prHeadings: ["修复"] } });
		await act(refetch);
		expect(check).toHaveValue("make check");
		const card = screen.getByTestId("project-gates").parentElement;
		fireEvent.click(
			within(card as HTMLElement).getByRole("button", { name: "保存" }),
		);
		await waitFor(() =>
			expect(server().githubGates).toMatchObject({
				push: true,
				checkCmd: "make check",
				prHeadings: ["修复"],
			}),
		);
	});
});

it("保存途中继续写的字：保存成功后还在，仍算没保存", async () => {
	let release = () => {};
	const gate = new Promise<void>((r) => {
		release = r;
	});
	const send = globalThis.fetch;
	vi.stubGlobal("fetch", async (req: Request, init?: RequestInit) => {
		const res = await send(req, init);
		if (req.method === "PATCH") await gate;
		return res;
	});
	mount(page("environment"));
	type(await setup(), "first");
	type(resume(), "warm");
	fireEvent.click(save());
	await waitFor(() => expect(server().setupScript).toBe("first"));
	type(await setup(), "first second");
	await act(async () => release());
	await waitFor(() => expect(save()).toBeEnabled());
	expect(await setup()).toHaveValue("first second");
	expect(resume()).toHaveValue("warm");
	expect(hasRegisteredUnsaved()).toBe(true);
	fireEvent.click(save());
	await waitFor(() => expect(server().setupScript).toBe("first second"));
});

it("手机横竖屏切换：表单不重建，写到一半的脚本与焦点还在", async () => {
	window.innerWidth = 390;
	mount(page("environment"));
	const el = await setup();
	el.focus();
	type(el, "make deps");
	el.setSelectionRange(2, 4);
	for (const w of [844, 390]) {
		act(() => {
			window.innerWidth = w;
			window.dispatchEvent(new Event("resize"));
		});
		expect(await setup()).toBe(el);
		expect(el).toHaveValue("make deps");
		expect(document.activeElement).toBe(el);
		expect([el.selectionStart, el.selectionEnd]).toEqual([2, 4]);
	}
});
