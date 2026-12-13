import { describe, expect, it } from "vitest";
import { localUrlPath } from "./local-url";

const T = "T-01a26a71-8673-7880-9d54-ccf8139a36f6";
const MAIN = "2026-12-12T13-29-16-131Z_01a26a71.jsonl";
const ROOT = `~/.oryn/threads/${T}/2026-12-12T13-29-16-131Z_01a26a71/local`;

describe("localUrlPath", () => {
	it("解析到主会话产物目录下的 local/；子 agent 的结果沿用顶层主会话的根，百分号编码按路径解码", () => {
		expect(localUrlPath(T, MAIN, "local://attached-video-9f2c.mp4")).toBe(
			`${ROOT}/attached-video-9f2c.mp4`,
		);
		expect(
			localUrlPath(
				T,
				"2026-12-12T13-29-16-131Z_01a26a71/0-Scout/0-Scout.1-Deep.jsonl",
				"local://plans/a%20b.md",
			),
		).toBe(`${ROOT}/plans/a b.md`);
	});

	it("不是 local://、不知道会话文件、相对路径为空或想跳出根目录时不解析", () => {
		for (const url of [
			"/home/user/a.mp4",
			"file:///a.mp4",
			"local://",
			"local://../x.mp4",
			"local://a/../../x",
			"local://%2E%2E/x",
			"local:///etc/passwd",
			"local://a\\..\\x",
			"local://a//b",
			"local://%ZZ",
		])
			expect(localUrlPath(T, MAIN, url), url).toBeNull();
		expect(localUrlPath(T, undefined, "local://a.mp4")).toBeNull();
		expect(localUrlPath(T, "notes.txt", "local://a.mp4")).toBeNull();
		expect(localUrlPath("../x", MAIN, "local://a.mp4")).toBeNull();
	});
});
