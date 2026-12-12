import { describe, expect, it } from "vitest";
import type { Schemas } from "../api/client";
import {
	effectiveLinkedSel,
	linkedProjectsField,
	toggleLinkedSel,
} from "./linked-selection";

function link(
	id: string,
	autoMount: boolean,
	available = true,
): Schemas["ProjectLink"] {
	return {
		projectId: "prj_main",
		linkedProjectId: id,
		linkedProjectName: id,
		mountName: id,
		autoMount,
		note: "",
		available,
	};
}

const LINKS = [
	link("core", true),
	link("docs", false),
	link("old", true, false),
];

describe("linked selection", () => {
	it("defaults to available auto-mount links while untouched", () => {
		expect(effectiveLinkedSel(null, LINKS)).toEqual(["core"]);
	});

	it("omits linkedProjects while untouched", () => {
		expect(linkedProjectsField(null, LINKS, true)).toEqual({});
	});

	it("sends an empty list after unchecking the default mount", () => {
		const sel = toggleLinkedSel(null, LINKS, "core");
		expect(sel).toEqual([]);
		expect(linkedProjectsField(sel, LINKS, true)).toEqual({
			linkedProjects: [],
		});
	});

	it("keeps the default mount when checking another link", () => {
		const sel = toggleLinkedSel(null, LINKS, "docs");
		expect(linkedProjectsField(sel, LINKS, true)).toEqual({
			linkedProjects: ["core", "docs"],
		});
	});

	it("drops links that became unavailable", () => {
		expect(linkedProjectsField(["old", "docs"], LINKS, true)).toEqual({
			linkedProjects: ["docs"],
		});
	});

	it("never sends linkedProjects outside a new orb", () => {
		expect(linkedProjectsField([], LINKS, false)).toEqual({});
	});
});
