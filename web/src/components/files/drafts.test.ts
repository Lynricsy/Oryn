import { beforeEach, describe, expect, it } from "vitest";
import {
	draftKey,
	draftStore,
	editDraft,
	followThreadOrb,
	markSaved,
} from "./drafts";

const base = { text: "old", etag: "1" };
const texts = () =>
	Object.fromEntries(
		Object.entries(draftStore.getState().drafts).map(([k, d]) => [k, d.text]),
	);

describe("线程换 orb 时的草稿", () => {
	beforeEach(() => draftStore.setState({ drafts: {} }));

	it("没保存的草稿跟到新 orb，别的来源不动", () => {
		followThreadOrb("T-1", "a");
		editDraft(draftKey("orb:a", "/x"), "mine", base);
		editDraft(draftKey("orb:z", "/x"), "other", base);
		followThreadOrb("T-1", "a");
		followThreadOrb("T-1", "b");
		expect(texts()).toEqual({ "orb:b|/x": "mine", "orb:z|/x": "other" });
	});

	it("保存途中换了 orb：应答回来后草稿清除，保存后又改的留着", () => {
		followThreadOrb("T-2", "c");
		for (const p of ["/saved", "/edited"])
			editDraft(draftKey("orb:c", p), "v1", base);
		followThreadOrb("T-2", "d");
		editDraft(draftKey("orb:d", "/edited"), "v2", base);
		markSaved(draftKey("orb:c", "/saved"), 1, "v1", "2");
		markSaved(draftKey("orb:c", "/edited"), 1, "v1", "2");
		expect(texts()).toEqual({ "orb:d|/edited": "v2" });
		expect(draftStore.getState().drafts["orb:d|/edited"]).toMatchObject({
			baseText: "v1",
			etag: "2",
		});
	});
});
