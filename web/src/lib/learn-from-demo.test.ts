import { beforeEach, describe, expect, it } from "vitest";
import i18n from "../i18n";
import {
	getComposerDraft,
	patchComposerDraft,
	resetComposerDrafts,
	takeComposerFiles,
} from "../state/composer-drafts";
import {
	demoVideoProblem,
	LEARN_DEMO_ACCEPT,
	LEARN_DEMO_MAX_BYTES,
	learnFromDemoMessage,
	queueLearnFromDemo,
} from "./learn-from-demo";

const T = "T-0193a1b2-0000-7000-8000-0000000000f1";

function sized(name: string, type: string, size: number): File {
	const f = new File(["x"], name, { type });
	Object.defineProperty(f, "size", { value: size });
	return f;
}

describe("learn-from-demo（M47 演示学技能入口一）", () => {
	beforeEach(() => resetComposerDrafts());

	it("固定提示按语言给出，都点名系统技能", () => {
		expect(learnFromDemoMessage("zh-CN")).toBe(
			"请用 learn-from-demonstration 从这段录像学成一个技能。",
		);
		expect(learnFromDemoMessage("en")).toBe(
			"Please use learn-from-demonstration to learn a skill from this recording.",
		);
		expect(learnFromDemoMessage()).toBe(learnFromDemoMessage(i18n.language));
	});

	it("只认 mp4 / webm / mov，且不超过 100 MiB", () => {
		expect(LEARN_DEMO_ACCEPT).toBe(
			".mp4,.webm,.mov,video/mp4,video/webm,video/quicktime",
		);
		expect(demoVideoProblem(sized("a.mp4", "video/mp4", 1))).toBeNull();
		expect(demoVideoProblem(sized("A.MOV", "", 1))).toBeNull();
		expect(demoVideoProblem(sized("clip", "video/webm", 1))).toBeNull();
		expect(demoVideoProblem(sized("a.mkv", "video/x-matroska", 1))).toBe(
			i18n.t("attachments.learnDemo.badType", { name: "a.mkv" }),
		);
		expect(
			demoVideoProblem(sized("a.mp4", "video/mp4", LEARN_DEMO_MAX_BYTES)),
		).toBeNull();
		expect(
			demoVideoProblem(sized("a.mp4", "video/mp4", LEARN_DEMO_MAX_BYTES + 1)),
		).toMatch(/a\.mp4/);
	});

	it("合格的视频进待加入附件、草稿待并入提示（同一行不重复）；不合格只写错误行", () => {
		const video = sized("a.webm", "video/webm", 10);
		expect(queueLearnFromDemo(T, video)).toBe(true);
		expect(takeComposerFiles(T)).toEqual([video]);
		expect(getComposerDraft(T).insert?.text).toBe(learnFromDemoMessage());
		patchComposerDraft(T, { text: learnFromDemoMessage(), insert: null });
		expect(queueLearnFromDemo(T, video)).toBe(true);
		expect(getComposerDraft(T).insert).toBeNull();

		resetComposerDrafts();
		expect(queueLearnFromDemo(T, sized("n.txt", "text/plain", 1))).toBe(false);
		expect(takeComposerFiles(T)).toEqual([]);
		expect(getComposerDraft(T).insert).toBeNull();
		expect(String(getComposerDraft(T).error)).toContain("n.txt");
	});
});
