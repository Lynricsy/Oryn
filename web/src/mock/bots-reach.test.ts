/**
 * mock 的「能碰到什么」（M48，`GET bots/{id}/reach`）：主 Bot / 专职 Bot / 不用电脑三种的工具组、两栏说明与放宽项，
 * 全局项取自各自的 mock，密钥只给名字；不存在的 Bot → 404。
 */
import { describe, expect, it } from "vitest";
import type { Schemas } from "../api/client";
import { M44_IDS, M46_IDS } from "./fixtures";
import { MockServer } from "./server";

type Reach = Schemas["BotReach"];

async function reach(
	server: MockServer,
	id: string,
): Promise<{ status: number; body: Reach }> {
	const res = await server.handleFetch(
		new Request(`http://mock/api/v1/bots/${id}/reach`),
	);
	if (!res) throw new Error("unhandled");
	return { status: res.status, body: (await res.json()) as Reach };
}

const keys = (rs: Schemas["BotReachRule"][]) => rs.map((r) => r.key);

describe("mock：bots/{id}/reach", () => {
	it("主 Bot：共享电脑没启动过，computer 组注「首次启动后出现」；没有私有记忆", async () => {
		const { status, body } = await reach(new MockServer(), M44_IDS.primary);
		expect(status).toBe(200);
		expect(body.toolGroups[0]).toMatchObject({
			name: "core",
			loadedByDefault: true,
		});
		expect(body.toolGroups.find((g) => g.name === "computer")?.note).toBe(
			"after_first_start",
		);
		expect(body.skills.pattern).toBe("bot-*");
		expect(body.memory.private).toBe(false);
		expect(keys(body.enforced)).not.toContain("private_memory");
		expect(keys(body.advisory)).toContain("computer_actions");
	});

	it("专职 Bot：私有记忆、技能白名单；全局项与放宽项；密钥只有名字", async () => {
		const { body } = await reach(new MockServer(), M44_IDS.researcher);
		expect(body.skills).toEqual({
			pattern: `b${M44_IDS.researcherShort}-*`,
			count: 1,
		});
		expect(keys(body.enforced)).toContain("private_memory");
		expect(keys(body.advisory)).toContain("persona");
		expect(body.secrets.envNames).toEqual(["NPM_TOKEN"]);
		expect(body.secrets.names).toContain("git/github.com/token");
		expect(body.warn.map((w) => w.key)).toEqual(
			expect.arrayContaining(["web_on", "gate_allow_rules", "ssh_automation"]),
		);
		expect(body.ssh.allowAutomation).toContain("bastion");
	});

	it("不用电脑：没有 computer 组，强制项有 no_computer；不存在 → 404", async () => {
		const server = new MockServer();
		const { body } = await reach(server, M46_IDS.writer);
		expect(body.computer.binding).toBe("none");
		expect(body.toolGroups.some((g) => g.name === "computer")).toBe(false);
		expect(keys(body.enforced)).toContain("no_computer");
		expect(keys(body.advisory)).not.toContain("computer_actions");
		expect((await reach(server, "bot_nope")).status).toBe(404);
	});
});
