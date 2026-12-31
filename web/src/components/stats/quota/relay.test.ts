import { describe, expect, it } from "vitest";
import type { Schemas } from "../../../api/client";
import type { RelayQuotaAccount } from "../../../api/relay-quota-queries";
import { alsoSignedIn, bindingOf, relayAccounts } from "./relay";

const account = (
	vendor: string | undefined,
	name = "me@example.com",
): RelayQuotaAccount => ({
	key: `${vendor}:${name}`,
	name,
	vendor,
	windows: [],
});
describe("这份额度给哪些模型用", () => {
	const a = { ...account("claude"), auto: ["brand:anthropic"] };

	it("没选过就用控制面自动对上的，对不上的为空", () => {
		expect(bindingOf({ mode: "auto", bindings: {} }, a)).toEqual({
			list: ["brand:anthropic"],
			auto: true,
		});
		expect(
			bindingOf({ mode: "auto", bindings: {} }, account(undefined)).list,
		).toEqual([]);
	});

	it("单独地址要主人确认过才算；清空过的不再自动对回来", () => {
		expect(bindingOf({ mode: "url", bindings: {} }, a).list).toEqual([]);
		expect(
			bindingOf({ mode: "url", bindings: { [a.key]: ["model:x"] } }, a),
		).toEqual({ list: ["model:x"], auto: false });
		expect(bindingOf({ mode: "auto", bindings: { [a.key]: [] } }, a)).toEqual({
			list: [],
			auto: false,
		});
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
