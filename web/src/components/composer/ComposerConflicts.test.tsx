/** 输入框上方没有送达的消息：自动发来的只能复制或丢弃，不能放进输入框；主人自己写的照旧。 */
import { act, render, screen, within } from "@testing-library/react";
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
});
