import { describe, expect, it } from "vitest";
import { ACCENTS } from "../state/theme";
import {
	ACCENT_HUE,
	buildRoleSlots,
	type CurrentModel,
	clampThinking,
	currentRoleIndex,
	DEFAULT_CYCLE_ORDER,
	hashHue,
	lastModelChangeRole,
	type ModelRef,
	parseCycleOrder,
	parseThinkingLevel,
	ROLE_PALETTE,
	type RoleEntry,
	type RoleSlot,
	recordedRoleIndex,
	resolveRoleValue,
	roleHue,
	rolePalette,
	sessionStartThinking,
	slotSelector,
	splitThinkingSuffix,
	stepRole,
	switchedThinking,
} from "./model-roles";
import type { SourceTrail } from "./turn-role";

/**
 * 夹具取自主人真实配置（~/.omp/agent/config.yml）经 oryn-core 18.19.0 `get_model_roles` / `get_settings` 回读的结果，
 * 只把 candidates 裁到相关的几个（真实数据里同一个 id 还挂在 deepseek 等转发 provider 下，保留一条用来验证 provider 精确匹配）。
 */
const CANDIDATES: ModelRef[] = [
	{ provider: "anthropic", id: "claude-fable-5-2", name: "Claude Fable 5.2" },
	{ provider: "anthropic", id: "claude-opus-5-5", name: "Claude Opus 5.5" },
	{ provider: "anthropic", id: "claude-sonnet-5-5", name: "Claude Sonnet 5.5" },
	{ provider: "deepseek", id: "claude-opus-5-5", name: "claude-opus-5-5" },
	{
		provider: "deepseek",
		id: "deepseek-flash",
		name: "DeepSeek V4.1 Flash 1017",
	},
	{ provider: "google", id: "gemini-4-carbon", name: "Gemini 4 Carbon" },
	{ provider: "openai", id: "gpt-6.1-sol", name: "GPT-6.1 Sol" },
];

const role = (
	id: string,
	name: string,
	model?: string,
	selected?: RoleEntry["selected"],
): RoleEntry => ({
	id,
	name,
	section: "chat",
	model,
	selected,
	candidates: CANDIDATES,
});

const REAL_ROLES: RoleEntry[] = [
	// `@Cyrene` 别名：omp 不给 selected
	role("default", "Default", "@Cyrene"),
	role("smol", "Fast", "anthropic/claude-sonnet-5-5:medium", {
		provider: "anthropic",
		id: "claude-sonnet-5-5",
		thinkingLevel: "medium",
	}),
	role("slow", "Thinking", "openai/gpt-6.1-sol:high", {
		provider: "openai",
		id: "gpt-6.1-sol",
		thinkingLevel: "high",
	}),
	role("commit", "Commit", "openai/gpt-6.1-sol:medium", {
		provider: "openai",
		id: "gpt-6.1-sol",
		thinkingLevel: "medium",
	}),
	role("Hyacinthia", "Hyacinthia", "anthropic/claude-fable-5-2:high", {
		provider: "anthropic",
		id: "claude-fable-5-2",
		thinkingLevel: "high",
	}),
	role("Nahida", "Nahida", "google/gemini-4-carbon:high", {
		provider: "google",
		id: "gemini-4-carbon",
		thinkingLevel: "high",
	}),
	role("Mare", "Mare", "openai/gpt-6.1-sol:high", {
		provider: "openai",
		id: "gpt-6.1-sol",
		thinkingLevel: "high",
	}),
	role("Cyrene", "Cyrene", "anthropic/claude-opus-5-5:high", {
		provider: "anthropic",
		id: "claude-opus-5-5",
		thinkingLevel: "high",
	}),
	role("Arianna", "Arianna", "deepseek/deepseek-flash:max", {
		provider: "deepseek",
		id: "deepseek-flash",
		thinkingLevel: "max",
	}),
];
const REAL_ORDER = ["Hyacinthia", "Nahida", "Mare", "Cyrene", "Arianna"];

const OPUS_HIGH: CurrentModel = {
	provider: "anthropic",
	id: "claude-opus-5-5",
	thinkingLevel: "high",
};
const SOL_HIGH: CurrentModel = {
	provider: "openai",
	id: "gpt-6.1-sol",
	thinkingLevel: "high",
};

const rolesMap = (list: RoleEntry[]) => new Map(list.map((r) => [r.id, r]));

describe("选择器解析", () => {
	it("拆 :level 后缀：完整名、无歧义缩写、max/auto；非法后缀不拆", () => {
		expect(splitThinkingSuffix("openai/gpt-6.1-sol:xhigh")).toEqual({
			base: "openai/gpt-6.1-sol",
			level: "xhigh",
		});
		expect(splitThinkingSuffix("x:max").level).toBe("max");
		expect(splitThinkingSuffix("x:auto").level).toBe("auto");
		expect(parseThinkingLevel("med")).toBe("medium");
		expect(parseThinkingLevel("m")).toBeUndefined();
		expect(splitThinkingSuffix("openrouter/x:exacto")).toEqual({
			base: "openrouter/x:exacto",
		});
	});

	it("persistent 后缀：完整名与无歧义缩写 pe / pers", () => {
		expect(
			splitThinkingSuffix("openai-codex/gpt-6.3-astra:persistent"),
		).toEqual({ base: "openai-codex/gpt-6.3-astra", level: "persistent" });
		expect(parseThinkingLevel("pe")).toBe("persistent");
		expect(parseThinkingLevel("pers")).toBe("persistent");
	});

	const ASTRA = ["low", "medium", "high", "xhigh", "max", "persistent"];
	const OPUS = ["low", "medium", "high", "xhigh", "max"];

	it("persistent 支持时原样保留", () => {
		expect(clampThinking("persistent", ASTRA)).toBe("persistent");
	});

	it("不支持时回退到模型默认档位，不降成 max；默认档位缺失或不在目录里时没有档位", () => {
		expect(clampThinking("persistent", OPUS, "high")).toBe("high");
		expect(clampThinking("persistent", OPUS, null)).toBeUndefined();
		expect(clampThinking("persistent", OPUS, undefined)).toBeUndefined();
		expect(
			clampThinking("persistent", ["low", "medium"], "max"),
		).toBeUndefined();
	});

	it("收窄普通深度时不会落到 persistent 上", () => {
		expect(clampThinking("max", ["low", "high", "persistent"])).toBe("high");
		expect(clampThinking("xhigh", ["max", "persistent"])).toBe("max");
		expect(clampThinking("high", ["persistent"])).toBeUndefined();
	});

	it("配置默认档位为 persistent 时新会话不让位给模型默认档位", () => {
		expect(sessionStartThinking(undefined, "persistent", "medium", ASTRA)).toBe(
			"persistent",
		);
		expect(sessionStartThinking(undefined, "persistent", "medium", OPUS)).toBe(
			"medium",
		);
	});

	it("切到不支持的模型时回退到它的默认档位", () => {
		expect(switchedThinking("persistent", "high", OPUS)).toBe("high");
		expect(switchedThinking("persistent", null, ASTRA)).toBe("persistent");
	});

	it("带 :level 的选择器（omp 没给 selected 时）解析出模型与显式级别", () => {
		const roles = rolesMap(REAL_ROLES);
		expect(
			resolveRoleValue("openai/gpt-6.1-sol:xhigh", roles, CANDIDATES),
		).toEqual({
			model: CANDIDATES[6],
			thinkingLevel: "xhigh",
		});
		// 裸 id、名字都能匹配，大小写不敏感
		expect(
			resolveRoleValue("DEEPSEEK-FLASH:max", roles, CANDIDATES).thinkingLevel,
		).toBe("max");
		expect(
			resolveRoleValue("gemini 4 carbon", roles, CANDIDATES).model?.id,
		).toBe("gemini-4-carbon");
		// provider 精确：deepseek/claude-opus-5-5 不会被认成 anthropic 的
		expect(
			resolveRoleValue("deepseek/claude-opus-5-5", roles, CANDIDATES).model
				?.provider,
		).toBe("deepseek");
		// 没写级别：沿用当前级别
		expect(
			resolveRoleValue("google/gemini-4-carbon", roles, CANDIDATES)
				.thinkingLevel,
		).toBeUndefined();
	});

	it("fallback chain 取第一个能解析的", () => {
		const r = resolveRoleValue(
			"nope/missing:high, google/gemini-4-carbon:low, openai/gpt-6.1-sol",
			rolesMap(REAL_ROLES),
			CANDIDATES,
		);
		expect(r).toEqual({ model: CANDIDATES[5], thinkingLevel: "low" });
	});

	it("@ 引用：default: @Cyrene 解析到 Cyrene 的模型与级别；链式引用；别名上的级别覆盖", () => {
		const roles = rolesMap([
			...REAL_ROLES,
			role("a", "a", "@b"),
			role("b", "b", "pi/Cyrene"),
		]);
		expect(resolveRoleValue("@Cyrene", roles, CANDIDATES)).toEqual({
			model: CANDIDATES[1],
			thinkingLevel: "high",
		});
		expect(resolveRoleValue("@a", roles, CANDIDATES).model?.id).toBe(
			"claude-opus-5-5",
		);
		expect(
			resolveRoleValue("@Cyrene:low", roles, CANDIDATES).thinkingLevel,
		).toBe("low");
		// `*` 是 default 的别名
		expect(resolveRoleValue("*", roles, CANDIDATES).model?.id).toBe(
			"claude-opus-5-5",
		);
	});

	it("@ 引用成环时不死循环、解析失败", () => {
		const roles = rolesMap([role("x", "x", "@y"), role("y", "y", "@x")]);
		expect(resolveRoleValue("@x", roles, CANDIDATES, "x")).toEqual({});
	});

	it("没配置的内置角色按 omp 的回退：tiny → smol、smol/slow → default", () => {
		const roles = rolesMap([
			role("default", "Default", "google/gemini-4-carbon"),
			role("smol", "Fast", "openai/gpt-6.1-sol:low"),
			role("tiny", "Tiny"),
			role("slow", "Thinking"),
		]);
		expect(resolveRoleValue("@tiny", roles, CANDIDATES)).toEqual({
			model: CANDIDATES[6],
			thinkingLevel: "low",
		});
		expect(resolveRoleValue("@slow", roles, CANDIDATES).model?.id).toBe(
			"gemini-4-carbon",
		);
	});

	it("裸模型名部分匹配（omp 子串回退）：sonnet:high 解析到唯一的 sonnet，级别照带", () => {
		const roles = rolesMap(REAL_ROLES);
		expect(resolveRoleValue("sonnet:high", roles, CANDIDATES)).toEqual({
			model: CANDIDATES[2],
			thinkingLevel: "high",
		});
		// 显示名也参与，大小写不敏感
		expect(resolveRoleValue("Carbon", roles, CANDIDATES).model?.id).toBe(
			"gemini-4-carbon",
		);
		// 多个命中：取池里最先出现的（候选在前）
		expect(resolveRoleValue("opus", roles, CANDIDATES).model).toEqual(
			CANDIDATES[1],
		);
	});

	it("部分匹配的候选优先：别名优先于定版；全是定版取 id 最大的", () => {
		const roles = new Map<string, RoleEntry>();
		const dated = [
			{ provider: "a", id: "claude-x-20250101" },
			{ provider: "a", id: "claude-x-20251201" },
		];
		expect(resolveRoleValue("claude-x", roles, dated).model?.id).toBe(
			"claude-x-20251201",
		);
		expect(
			resolveRoleValue("claude-x", roles, [
				...dated,
				{ provider: "a", id: "claude-x-latest" },
			]).model?.id,
		).toBe("claude-x-latest");
	});

	it("部分匹配不吞思考后缀；字面档位 id 优先；provider/id 仍严格", () => {
		const roles = new Map<string, RoleEntry>();
		const pool = [
			{ provider: "k", id: "kimi-for-coding-highspeed" },
			{ provider: "r", id: "auto-router:low" },
		];
		// `:high` 被切成级别，不会把 kimi-for-coding:high 部分匹配成 …-highspeed 后丢掉级别
		expect(resolveRoleValue("kimi-for-coding:high", roles, pool)).toEqual({
			model: pool[0],
			thinkingLevel: "high",
		});
		// 部分匹配到的 id 恰好以 `:low` 结尾：是字面档位模型，不当级别
		expect(resolveRoleValue("router:low", roles, pool)).toEqual({
			model: pool[1],
		});
		// provider 存在时 provider/id 不做部分匹配
		expect(
			resolveRoleValue("anthropic/sonnet", roles, CANDIDATES).model,
		).toBeUndefined();
		// 非法后缀当噪音切掉后，外层级别也不采用
		expect(resolveRoleValue("sonnet:bogus:high", roles, CANDIDATES)).toEqual({
			model: CANDIDATES[2],
		});
	});

	it("buildRoleSlots：只写裸模型名的角色可用，不再标 unresolved", () => {
		const [s] = buildRoleSlots(
			["fast"],
			[{ id: "fast", name: "fast", model: "sonnet:high" }],
			[{ provider: "anthropic", id: "claude-sonnet-5" }],
			SOL_HIGH,
		);
		expect(s).toMatchObject({
			status: "ok",
			model: { provider: "anthropic", id: "claude-sonnet-5" },
			thinkingLevel: "high",
		});
	});
});

describe("buildRoleSlots", () => {
	it("按 cycleOrder 排列，自定义角色原样保留名字，selected 的级别一起带上", () => {
		const slots = buildRoleSlots(REAL_ORDER, REAL_ROLES, [], OPUS_HIGH);
		expect(slots.map((s) => [s.id, s.name, s.status, slotSelector(s)])).toEqual(
			[
				["Hyacinthia", "Hyacinthia", "ok", "anthropic/claude-fable-5-2:high"],
				["Nahida", "Nahida", "ok", "google/gemini-4-carbon:high"],
				["Mare", "Mare", "ok", "openai/gpt-6.1-sol:high"],
				["Cyrene", "Cyrene", "ok", "anthropic/claude-opus-5-5:high"],
				["Arianna", "Arianna", "ok", "deepseek/deepseek-flash:max"],
			],
		);
		expect(slots[3]?.model?.name).toBe("Claude Opus 5.5");
	});

	it("没有 selected 的 default（@Cyrene）照 omp 规则解析，不被丢掉", () => {
		const [def] = buildRoleSlots(["default"], REAL_ROLES, [], SOL_HIGH);
		expect(def).toMatchObject({
			id: "default",
			status: "ok",
			raw: "@Cyrene",
			model: { provider: "anthropic", id: "claude-opus-5-5" },
			thinkingLevel: "high",
		});
	});

	it("default 没配置时用当前模型（同 omp）", () => {
		const [def] = buildRoleSlots(
			["default"],
			[role("default", "Default")],
			[],
			SOL_HIGH,
		);
		expect(def).toMatchObject({
			status: "ok",
			model: { provider: "openai", id: "gpt-6.1-sol" },
		});
		expect(def?.thinkingLevel).toBeUndefined();
	});

	it("解析不出来的保留为禁用项，位置不变；可用模型列表也参与匹配", () => {
		const slots = buildRoleSlots(
			["smol", "ghost", "lost", "extra"],
			[
				role("smol", "Fast", "anthropic/claude-sonnet-5-5:medium"),
				role("lost", "lost", "nope/unknown:high, @nobody"),
				{ id: "extra", name: "extra", model: "kimi-k3:high" },
			],
			[{ provider: "moonshot", id: "kimi-k3", name: "Kimi K3" }],
			SOL_HIGH,
		);
		expect(slots.map((s) => [s.id, s.status])).toEqual([
			["smol", "ok"],
			["ghost", "unconfigured"],
			["lost", "unresolved"],
			["extra", "ok"],
		]);
		expect(slots[2]?.raw).toBe("nope/unknown:high, @nobody");
		expect(slots[3]?.model?.provider).toBe("moonshot");
	});
});

describe("当前角色", () => {
	const slots = buildRoleSlots(
		["slow", ...REAL_ORDER, "commit"],
		REAL_ROLES,
		[],
		SOL_HIGH,
	);
	const idOf = (i: number) => slots[i]?.id;

	it("(a) 本地记忆的模型与级别仍是当前状态时优先（网页 set_model 让 omp 记成 default 也不影响）", () => {
		const i = currentRoleIndex(
			slots,
			SOL_HIGH,
			{
				role: "Mare",
				provider: "openai",
				id: "gpt-6.1-sol",
				thinkingLevel: "high",
			},
			"default",
		);
		expect(idOf(i)).toBe("Mare");
	});

	it("记忆过期（级别变了）就不再信它", () => {
		const cur = { ...SOL_HIGH, thinkingLevel: "medium" };
		const i = currentRoleIndex(slots, cur, {
			role: "Mare",
			provider: "openai",
			id: "gpt-6.1-sol",
			thinkingLevel: "high",
		});
		// (c) 模型 + 级别：commit 是 medium
		expect(idOf(i)).toBe("commit");
	});

	it("(b) 最后一条 model_change 的 role，且它的模型仍是当前模型", () => {
		expect(idOf(currentRoleIndex(slots, SOL_HIGH, undefined, "Mare"))).toBe(
			"Mare",
		);
		// role 的模型已不是当前模型：不采用
		expect(idOf(currentRoleIndex(slots, SOL_HIGH, undefined, "Cyrene"))).toBe(
			"slow",
		);
	});

	it("(c) 模型 + 级别都一致的取 cycleOrder 里最先出现的（slow 与 Mare 完全相同时取 slow）", () => {
		expect(idOf(currentRoleIndex(slots, SOL_HIGH))).toBe("slow");
	});

	it("(d) 都不命中返回 -1，轮换从头开始", () => {
		const cur = { provider: "x", id: "y" };
		expect(currentRoleIndex(slots, cur)).toBe(-1);
		expect(idOf(stepRole(slots, -1, 1) ?? -1)).toBe(idOf(1));
	});

	it("真机回读：网页选了 Mare 后 omp 记下 role=default，仍认出 Mare，Ctrl+P 下一个是 Cyrene", () => {
		const cycle = buildRoleSlots(REAL_ORDER, REAL_ROLES, [], SOL_HIGH);
		const entries = [
			{
				type: "model_change",
				payload: { model: "openai/gpt-6.1-sol", role: "default" },
			},
		];
		const i = currentRoleIndex(
			cycle,
			SOL_HIGH,
			{
				role: "Mare",
				provider: "openai",
				id: "gpt-6.1-sol",
				thinkingLevel: "high",
			},
			lastModelChangeRole(entries),
		);
		expect(cycle[i]?.id).toBe("Mare");
		expect(cycle[stepRole(cycle, i, 1) ?? -1]?.id).toBe("Cyrene");
		// 选了 Cyrene 之后回读：不是 default
		const j = currentRoleIndex(
			cycle,
			OPUS_HIGH,
			{
				role: "Cyrene",
				provider: "anthropic",
				id: "claude-opus-5-5",
				thinkingLevel: "high",
			},
			"default",
		);
		expect(cycle[j]?.id).toBe("Cyrene");
	});

	it("没有本地记忆时（换了浏览器），model_change 的 default 不可信：对话框里打勾在 Cyrene 而不是 default", () => {
		const list = buildRoleSlots(
			[...REAL_ORDER, "default"],
			REAL_ROLES,
			[],
			OPUS_HIGH,
		);
		const i = currentRoleIndex(list, OPUS_HIGH, undefined, "default");
		expect(list[i]?.id).toBe("Cyrene");
	});

	it("记忆里的角色已改配到别的模型：不再信它，按当前模型认出真正的角色，Ctrl+P 从那里轮换", () => {
		// 记下时 Hyacinthia 配的是 gemini-4-carbon:high；之后改成 claude-fable-5-2，Nahida 仍是 gemini，会话仍跑 gemini
		const cycle = buildRoleSlots(REAL_ORDER, REAL_ROLES, [], undefined);
		const cur: CurrentModel = {
			provider: "google",
			id: "gemini-4-carbon",
			thinkingLevel: "high",
		};
		const i = currentRoleIndex(cycle, cur, {
			role: "Hyacinthia",
			provider: "google",
			id: "gemini-4-carbon",
			thinkingLevel: "high",
		});
		expect(cycle[i]?.id).toBe("Nahida");
		expect(cycle[stepRole(cycle, i, 1) ?? -1]?.id).toBe("Mare");
	});
});

describe("stepRole", () => {
	const slots = buildRoleSlots(
		["a", "b", "c", "d"],
		[
			role("a", "a", "openai/gpt-6.1-sol"),
			role("b", "b", "nope/none"),
			role("c", "c", "google/gemini-4-carbon"),
			role("d", "d", "anthropic/claude-opus-5-5"),
		],
		[],
		undefined,
	);

	it("正反向取模，跳过禁用格", () => {
		expect(stepRole(slots, 0, 1)).toBe(2);
		expect(stepRole(slots, 3, 1)).toBe(0);
		expect(stepRole(slots, 0, -1)).toBe(3);
		expect(stepRole(slots, 2, -1)).toBe(0);
	});

	it("可用格少于 2 个时返回 undefined", () => {
		expect(stepRole(slots.slice(0, 2), 0, 1)).toBeUndefined();
	});
});

describe("其余", () => {
	it("cycleOrder 不是字符串数组时用默认值", () => {
		expect(parseCycleOrder(["Mare", 3, ""])).toEqual(["Mare"]);
		expect(parseCycleOrder(undefined)).toEqual([...DEFAULT_CYCLE_ORDER]);
		expect(parseCycleOrder([])).toEqual([...DEFAULT_CYCLE_ORDER]);
	});

	it("最后一条 model_change 的 role；空 role 视为没有", () => {
		expect(
			lastModelChangeRole([
				{ type: "model_change", payload: { role: "smol" } },
				{ type: "message", payload: {} },
			]),
		).toBe("smol");
		expect(
			lastModelChangeRole([
				{ type: "model_change", payload: { role: "smol" } },
				{ type: "model_change", payload: {} },
			]),
		).toBeUndefined();
	});

	it("色相：轨道按位置取色板（8 色循环），其余内置固定、未知按名字哈希且稳定", () => {
		expect(roleHue("Mare", 2)).toBe("var(--role-h-2)");
		expect(roleHue("Mare", 9)).toBe("var(--role-h-1)");
		expect(roleHue("smol")).toBe("var(--role-h-smol)");
		expect(roleHue("Hyacinthia")).toBe(String(hashHue("Hyacinthia")));
		expect(roleHue("Hyacinthia")).toBe(roleHue("Hyacinthia"));
		expect(roleHue("constructor")).toBe(String(hashHue("constructor")));
	});

	it("色相：轨道色板跳过和当前强调色相差 ≤25° 的色相，石墨不跳", () => {
		// 青碧 205：跳过 180（差 25）与 225（差 20），可用序号 0 1 3 5 6 7
		expect(rolePalette("teal")).toEqual([0, 1, 3, 5, 6, 7]);
		expect(roleHue("Mare", 2, "teal")).toBe("var(--role-h-3)");
		expect(roleHue("Mare", 6, "teal")).toBe("var(--role-h-0)");
		expect(rolePalette("cobalt")).not.toContain(0);
		expect(rolePalette("violet")).toEqual([1, 2, 4, 5, 6, 7]);
		expect(rolePalette("berry")).not.toContain(6);
		expect(rolePalette("fox")).not.toContain(1);
		expect(rolePalette("graphite")).toEqual([0, 1, 2, 3, 4, 5, 6, 7]);
		for (const accent of ACCENTS) {
			const ah = ACCENT_HUE[accent];
			if (ah === undefined) continue;
			for (const i of rolePalette(accent)) {
				const d = Math.abs((ROLE_PALETTE[i] ?? 0) - ah) % 360;
				expect(Math.min(d, 360 - d)).toBeGreaterThan(25);
			}
		}
	});
});

describe("recordedRoleIndex（有来源记录的线程只认记录）", () => {
	const slots: RoleSlot[] = ["Hyacinthia", "Nahida", "Mare", "Cyrene"].map(
		(id, i) => ({
			id,
			name: id,
			status: "ok",
			model: [
				{ provider: "anthropic", id: "claude-fable-5-2" },
				{ provider: "google", id: "gemini-4-carbon" },
				{ provider: "openai", id: "gpt-6.1-sol" },
				{ provider: "anthropic", id: "claude-opus-5-5" },
			][i],
		}),
	);
	const sol: CurrentModel = { provider: "openai", id: "gpt-6.1-sol" };
	const opus: CurrentModel = { provider: "anthropic", id: "claude-opus-5-5" };
	const trail = (record?: SourceTrail["record"], fallback = false) => ({
		record,
		fallback,
		tracked: true,
	});

	it("role 记录且模型一致 → 该格；alias 只在 role 不在轨道时用", () => {
		expect(
			recordedRoleIndex(
				slots,
				sol,
				trail({ source: "role", role: "Mare", model: "openai/gpt-6.1-sol" }),
			),
		).toBe(2);
		expect(
			recordedRoleIndex(
				slots,
				opus,
				trail({
					source: "startup",
					role: "default",
					alias: "Cyrene",
					model: "anthropic/claude-opus-5-5",
				}),
			),
		).toBe(3);
	});

	it("手动选了 Mare 的同一模型 → 不高亮（负向：不按模型匹配）", () => {
		const t = trail({ source: "manual", model: "openai/gpt-6.1-sol" });
		expect(recordedRoleIndex(slots, sol, t)).toBe(-1);
		// 对照：没有记录的线程走旧逻辑，按模型匹配能认出 Mare
		expect(currentRoleIndex(slots, sol)).toBe(2);
	});

	it("记录失效、回退中、模型不一致 → 不高亮", () => {
		expect(recordedRoleIndex(slots, sol, trail(undefined))).toBe(-1);
		const mare = {
			source: "role",
			role: "Mare",
			model: "openai/gpt-6.1-sol",
		} as const;
		expect(recordedRoleIndex(slots, sol, trail(mare, true))).toBe(-1);
		expect(recordedRoleIndex(slots, opus, trail(mare))).toBe(-1);
		expect(recordedRoleIndex(slots, undefined, trail(mare))).toBe(-1);
	});
});
