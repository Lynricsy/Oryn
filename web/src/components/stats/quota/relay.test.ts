import { describe, expect, it } from "vitest";
import type { Schemas } from "../../../api/client";
import type { CatalogModel } from "../../../api/model-catalog-queries";
import type { RelayQuotaAccount } from "../../../api/relay-quota-queries";
import {
	alsoSignedIn,
	bindingCovers,
	bindingOf,
	providerModels,
	relayAccounts,
} from "./relay";

const catalog = (...ids: string[]) =>
	providerModels(
		ids.map((id) => ({ id, provider: "p", kind: "chat" }) as CatalogModel),
		"p",
	);
const account = (
	vendor: string | undefined,
	name = "me@example.com",
): RelayQuotaAccount => ({
	key: `${vendor}:${name}`,
	name,
	vendor,
	windows: [],
});
const quota = (
	accounts: RelayQuotaAccount[],
	extra: { mode?: "auto" | "url"; bindings?: Record<string, string[]> } = {},
) => ({
	mode: extra.mode ?? ("auto" as const),
	bindings: extra.bindings ?? {},
	reading: { source: "contract" as const, accounts, issues: [] },
});

describe("这份额度给哪些模型用", () => {
	const mixed = catalog("claude-opus-5-5", "gpt-6.3-astra", "house-long");

	it("账号和模型是同一家的自动对上", () => {
		const a = account("claude");
		const { list, auto } = bindingOf(quota([a, account("chatgpt")]), a, mixed);
		expect(auto).toBe(true);
		expect(bindingCovers(list, "claude-opus-5-5")).toBe(true);
		expect(bindingCovers(list, "gpt-6.3-astra")).toBe(false);
	});

	it("没说是哪家的：只有一个账号、模型也只有一家才对上，否则不猜", () => {
		const a = account(undefined, "Budget");
		expect(bindingOf(quota([a]), a, catalog("glm-5", "glm-4")).list).toEqual([
			"brand:zhipu",
		]);
		expect(bindingOf(quota([a]), a, mixed).list).toEqual([]);
		expect(
			bindingOf(quota([a, account("claude")]), a, catalog("glm-5")).list,
		).toEqual([]);
	});

	it("一份额度管几家的（Antigravity）不按厂家对", () => {
		const a = account("antigravity");
		const models = catalog("gemini-3.5-pro", "claude-opus-5-5");
		expect(bindingOf(quota([a]), a, models).list).toEqual([]);
	});

	it("单独地址要主人确认过才算，确认过的照主人选的", () => {
		const a = account("claude");
		expect(bindingOf(quota([a], { mode: "url" }), a, mixed).list).toEqual([]);
		const chosen = quota([a], {
			mode: "url",
			bindings: { [a.key]: ["model:house-long"] },
		});
		const { list, auto } = bindingOf(chosen, a, mixed);
		expect(auto).toBe(false);
		expect(bindingCovers(list, "house-long")).toBe(true);
		expect(bindingCovers(list, "claude-opus-5-5")).toBe(false);
	});

	it("主人清空过的就是不给任何模型用，不再自动对回来", () => {
		const a = account("claude");
		expect(
			bindingOf(quota([a], { bindings: { [a.key]: [] } }), a, mixed),
		).toEqual({ list: [], auto: false });
	});
});

describe("同一个账号又直接登录又从反代读到", () => {
	const logins = (disabled: boolean): Schemas["ProviderLoginList"] => ({
		providers: [
			{
				provider: "anthropic",
				models: [],
				shadowed: false,
				accounts: [{ id: 1, type: "oauth", email: "Me@Example.com", disabled }],
			},
		],
	});

	it("厂家和邮箱都相同才算；直接登录的失效时两份都留", () => {
		expect(alsoSignedIn(account("claude"), logins(false))).toBe(true);
		expect(alsoSignedIn(account("claude"), logins(true))).toBe(false);
		expect(alsoSignedIn(account("chatgpt"), logins(false))).toBe(false);
		expect(alsoSignedIn(account("claude", "me"), logins(false))).toBe(false);
	});
});

describe("读数换成账号", () => {
	it("认得厂家的用厂家的名字，对方起的名字只用来区分；不认得的用对方的名字", () => {
		const [known, other] = relayAccounts("p", {
			source: "contract",
			issues: [],
			accounts: [account("claude"), account(undefined, "Budget")],
		});
		expect(known).toMatchObject({ name: "Claude Code", who: "me@example.com" });
		expect(other).toMatchObject({ name: "Budget", who: "", logo: "" });
	});

	it("整份没读到、或这个账号没读到时标成旧数；登录过期标成失效", () => {
		const read = (error?: "login_expired" | "unavailable", all = false) =>
			relayAccounts("p", {
				source: "contract",
				issues: [],
				accounts: [{ ...account("claude"), error }],
				...(all && { error: { code: "timeout" as const } }),
			})[0];
		expect(read()).toMatchObject({ stale: false, disabled: false });
		expect(read("unavailable")).toMatchObject({ stale: true, disabled: false });
		expect(read(undefined, true)).toMatchObject({ stale: true });
		expect(read("login_expired")).toMatchObject({
			stale: false,
			disabled: true,
		});
	});
});
