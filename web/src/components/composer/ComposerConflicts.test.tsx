/** 输入框上方没有送达的消息：自动发来的只能复制或丢弃，不能放进输入框；主人自己写的照旧。 */
import { act, fireEvent, render, screen, within } from "@testing-library/react";
import { createRef } from "react";
import { afterEach, describe, expect, it, vi } from "vitest";
import i18n from "../../i18n";
import {
	type ComposerConflict,
	ensureComposerSync,
	resetComposerSync,
} from "../../state/composer-sync";
import { ComposerConflicts } from "./ComposerConflicts";

const T = "T-1";
const copy = (device: string, createdAt: number): ComposerConflict => ({
	id: `tcc_${createdAt}`,
	device,
	text: device,
	state: "",
	baseRev: 0,
	createdAt,
});

describe("ComposerConflicts", () => {
	afterEach(() => {
		resetComposerSync();
		vi.unstubAllGlobals();
	});

	it.each(["unsent-tcc_1-unknown-auto", "recalled-tcc_1-main-auto"])(
		"自动消息（%s）没有「插入」「替换」，主人的消息有",
		async (auto) => {
			vi.stubGlobal(
				"fetch",
				vi.fn(async () =>
					Response.json({
						rev: 1,
						text: "",
						state: "",
						updatedAt: 1,
						conflicts: [copy("unsent-tcc_2-unsure", 2)],
						autoCopies: [copy(auto, 1)],
						withheld: { rev: 0, items: [], redactions: [], recalls: [] },
					}),
				),
			);
			render(<ComposerConflicts threadId={T} inputRef={createRef()} />);
			await act(async () => ensureComposerSync(T));
			const cards = await screen.findAllByRole("region");
			const buttons = cards.map((c) =>
				within(c)
					.getAllByRole("button")
					.map((b) => b.textContent),
			);
			const copyLabel = i18n.t("common.copy");
			const insert = i18n.t("composer.sync.insert");
			const replace = i18n.t("composer.sync.replace");
			const dismiss = i18n.t("composer.sync.dismiss");
			expect(buttons).toEqual([
				[copyLabel, dismiss],
				[copyLabel, insert, replace, dismiss],
			]);
			expect(cards[0]).toHaveTextContent("复制后由你发出，会按你的指令处理");
			expect(cards[1]).not.toHaveTextContent("复制后由你发出");
		},
	);

	it("自动消息多于一条时折起来：主人自己的照旧直接列出，展开后逐条能复制、丢弃，只丢弃点的那一条", async () => {
		vi.stubGlobal(
			"fetch",
			vi.fn(async () =>
				Response.json({
					rev: 1,
					text: "",
					state: "",
					updatedAt: 1,
					conflicts: [copy("unsent-tcc_4-unsure", 4)],
					autoCopies: [
						copy("unsent-tcc_1-unknown-auto", 1),
						copy("unsent-tcc_2-failed-auto", 2),
						copy("unsent-tcc_3-unknown-auto", 3),
					],
					withheld: { rev: 0, items: [], redactions: [], recalls: [] },
				}),
			),
		);
		render(<ComposerConflicts threadId={T} inputRef={createRef()} />);
		await act(async () => ensureComposerSync(T));
		const toggle = await screen.findByRole("button", {
			name: /3 条自动消息没有确认送达/,
		});
		expect(toggle).toHaveAttribute("aria-expanded", "false");
		expect(screen.getByText("unsent-tcc_4-unsure")).toBeInTheDocument();
		expect(screen.queryByText("unsent-tcc_1-unknown-auto")).toBeNull();

		fireEvent.click(toggle);
		const group = screen.getByRole("region", { name: /3 条自动消息/ });
		const cards = within(group).getAllByRole("region");
		expect(cards).toHaveLength(3);
		const card = screen
			.getByText("unsent-tcc_2-failed-auto")
			.closest("section") as HTMLElement;
		expect(within(card).getByRole("button", { name: "复制" })).toBeVisible();
		expect(within(card).queryByRole("button", { name: "插入" })).toBeNull();
		await act(async () => {
			fireEvent.click(within(card).getByRole("button", { name: "丢弃" }));
		});
		expect(screen.queryByText("unsent-tcc_2-failed-auto")).toBeNull();
		expect(screen.getByText("unsent-tcc_1-unknown-auto")).toBeInTheDocument();
		expect(screen.getByText("unsent-tcc_4-unsure")).toBeInTheDocument();
	});
});
