import {
	act,
	fireEvent,
	render,
	screen,
	waitFor,
	within,
} from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import i18n from "../../i18n";
import { installContextMenu } from "../../lib/context-menu/dispatch";
import { closeContextMenu } from "../../lib/context-menu/store";
import { getComposerDraft } from "../../state/composer-drafts";
import { ContextMenuHost } from "../ui/ContextMenu";
import { type DiffGroup, DiffStack } from "./DiffStack";
import { setDiffSplit } from "./diff-view";
import type { GitFileChange, GitFileDiff } from "./git";

const t = (k: string) => i18n.t(k as never) as unknown as string;

const file = (path: string, more: Partial<GitFileChange> = {}) =>
	({
		path,
		status: "modified",
		additions: 1,
		deletions: 1,
		binary: false,
		...more,
	}) as GitFileChange;
const patch = (f: GitFileChange): GitFileDiff => ({
	path: f.path,
	kind: f.binary ? "binary" : "text",
	patch: f.binary
		? ""
		: `--- a/${f.path}\n+++ b/${f.path}\n@@ -7,2 +7,2 @@\n const keep = 1;\n-const <old> = 1;\n+const <new> = "${f.path}";\n`,
	truncated: false,
});

let asked: string[];
let fail: Set<string>;
const group = (repo: string, files: GitFileChange[]): DiffGroup => ({
	source: {
		key: "test",
		repo,
		load: async (f) => {
			asked.push(`${repo}:${f.path}`);
			if (fail.has(f.path)) throw new Error("断了");
			return patch(f);
		},
	},
	files,
});
const show = (groups: DiffGroup[], threadId?: string) =>
	render(
		<>
			<DiffStack groups={groups} threadId={threadId} />
			<ContextMenuHost />
		</>,
	);
const rows = () => screen.getByTestId("diff-rows");
const head = (path: string) =>
	within(
		rows().querySelector(`[data-stack-head="${path}"]`) as HTMLElement,
	).getAllByRole("button")[0] as HTMLElement;

let off: () => void;
beforeEach(() => {
	vi.spyOn(HTMLElement.prototype, "clientHeight", "get").mockReturnValue(600);
	asked = [];
	fail = new Set();
	off = installContextMenu();
});
afterEach(() => {
	act(() => closeContextMenu());
	off();
	vi.restoreAllMocks();
});

describe("连续审阅", () => {
	it("锁文件与二进制先收着、不取内容；点开锁文件才取，点开二进制写明看不了", async () => {
		show([
			group("主仓库", [
				file("a.ts"),
				file("bun.lock"),
				file("logo.png", { binary: true }),
			]),
		]);
		await waitFor(() => expect(rows()).toHaveTextContent('"a.ts"'));
		expect(asked).toEqual(["主仓库:a.ts"]);
		expect(head("bun.lock")).toHaveAttribute("aria-expanded", "false");
		fireEvent.click(head("bun.lock"));
		await waitFor(() => expect(rows()).toHaveTextContent('"bun.lock"'));
		fireEvent.click(head("logo.png"));
		await waitFor(() =>
			expect(rows()).toHaveTextContent(t("turnCard.binaryHint")),
		);
	});

	it("几十个文件只取看得到的附近几个", async () => {
		show([
			group(
				"主仓库",
				Array.from({ length: 80 }, (_, i) =>
					file(`f${i}.ts`, { additions: 60, deletions: 0 }),
				),
			),
		]);
		await waitFor(() => expect(rows()).toHaveTextContent('"f0.ts"'));
		await act(() => new Promise((r) => setTimeout(r, 400)));
		expect(asked.length).toBeLessThan(40);
		expect(new Set(asked).size).toBe(asked.length);
	});

	it("一个文件取不到不影响别的，能重试", async () => {
		fail.add("a.ts");
		show([group("主仓库", [file("a.ts"), file("b.ts")])]);
		await waitFor(() => expect(rows()).toHaveTextContent('"b.ts"'));
		const retry = await screen.findByRole("button", {
			name: t("loadState.retry"),
		});
		fail.clear();
		fireEvent.click(retry);
		await waitFor(() => expect(rows()).toHaveTextContent('"a.ts"'));
	});

	it("一个文件左右滑不带动别的文件；收起再展开还在原处", async () => {
		show([group("主仓库", [file("a.ts"), file("b.ts")])]);
		await waitFor(() => expect(rows()).toHaveTextContent('"b.ts"'));
		const lane = (path: string) =>
			[...rows().querySelectorAll<HTMLElement>("[data-stack-lane]")].find((e) =>
				e.dataset.stackLane?.endsWith(`\0${path}`),
			) as HTMLElement;
		const slide = lane("a.ts");
		expect(slide).toHaveTextContent('"a.ts"');
		expect(slide).not.toHaveTextContent('"b.ts"');
		slide.scrollLeft = 120;
		fireEvent.scroll(slide);
		expect(lane("b.ts").scrollLeft).toBe(0);
		fireEvent.click(head("a.ts"));
		await waitFor(() => expect(lane("a.ts")).toBeUndefined());
		fireEvent.click(head("a.ts"));
		await waitFor(() => expect(lane("a.ts").scrollLeft).toBe(120));
	});

	it("代码里的尖括号原样显示，不当成标签", async () => {
		show([group("主仓库", [file("a.ts")])]);
		await waitFor(() => expect(rows()).toHaveTextContent("const <new> ="));
		expect(rows().querySelector("new, old")).toBeNull();
	});

	it.each([
		["单栏", false],
		["并排", true],
	])(
		"两个仓库里的同名文件（%s）：右键引用的是点中的那个仓库、那个文件的行",
		async (_, split) => {
			const T = `T-diff-stack-${split}`;
			setDiffSplit(split);
			show(
				[group("主仓库", [file("a.ts")]), group("oryn-core", [file("a.ts")])],
				T,
			);
			await waitFor(() => expect(asked).toHaveLength(2));
			const line = await waitFor(() => {
				const el = split
					? rows().querySelector('[data-f="1"] [data-side="new"].tv-stack--add')
					: rows().querySelector('[data-f="1"].tv-stack--add');
				expect(el).not.toBeNull();
				return el as HTMLElement;
			});
			fireEvent.contextMenu(line, { clientX: 5, clientY: 5 });
			fireEvent.click(
				await screen.findByRole("menuitem", { name: t("review.explainHere") }),
			);
			const text = getComposerDraft(T).insert?.text ?? "";
			expect(text).toContain("oryn-core");
			expect(text).toContain("a.ts");
			expect(text).toContain('+const <new> = "a.ts";');
			expect(text).toMatch(/@@ -\d+,0 \+8,1 @@/);
		},
	);
});
