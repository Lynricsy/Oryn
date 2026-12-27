import { describe, expect, it } from "vitest";
import type { RoleOption } from "../components/composer/RoleCapsule";
import type { PickerModel } from "./model-picker";
import { clashOf, type Doer, resolveChecker } from "./review-pick";

const role = (id: string, model?: string, alias?: RoleOption): RoleOption => ({
	role: id,
	name: id,
	hue: "0",
	identity: undefined,
	of: "role",
	inCycle: true,
	alias,
	model: model
		? {
				provider: model.split("/")[0] as string,
				id: model.split("/")[1] as string,
			}
		: undefined,
});
const ju = role("ju", "anthropic/claude-opus-5-6");
const chi = role("chi", "openai/gpt-6.3-astra");
const roles = [
	ju,
	role("near", "anthropic/claude-sonnet-5"),
	role("twin", "openrouter/claude-opus-5-6"),
	chi,
	role("slow", "openai/gpt-6.3-astra", chi),
	role("bare"),
];
const by = (id: string): Doer => ({
	who: { role: id },
	model: roles.find((r) => r.role === id)?.model,
});

describe("clashOf", () => {
	it("认得出同一个角色、别名和换了服务的同一个模型", () => {
		expect(clashOf(by("ju"), roles, { role: "ju" })?.kind).toBe("self");
		expect(clashOf(by("chi"), roles, { role: "slow" })?.kind).toBe("alias");
		expect(clashOf(by("slow"), roles, { role: "chi" })?.kind).toBe("alias");
		expect(clashOf(by("ju"), roles, { role: "twin" })?.kind).toBe("model");
		expect(clashOf(by("ju"), roles, { role: "near" })).toBeUndefined();
	});
});

describe("resolveChecker", () => {
	it("缺省挑别家的模型，不挑同一家的", () => {
		expect(resolveChecker({}, by("ju"), roles, [])).toEqual({ role: "chi" });
	});
	it("选过的人后来负责做，就自动换一个", () => {
		expect(resolveChecker({ role: "chi" }, by("chi"), roles, [])).toEqual({
			role: "ju",
		});
	});
	it("刚没查成的模型不再挑，它的别名也不挑", () => {
		expect(resolveChecker({}, by("ju"), roles, [], chi.model)).toEqual({
			role: "near",
		});
	});
	it("角色都不行时从模型里挑，全都一样就给不出来", () => {
		const m = (selector: string, unavailable?: string): PickerModel => ({
			provider: selector.split("/")[0] as string,
			id: selector.split("/")[1] as string,
			name: selector,
			selector,
			unavailable,
		});
		expect(
			resolveChecker(
				{},
				by("ju"),
				[ju],
				[m("anthropic/claude-opus-5-6"), m("x/a", "没配置"), m("x/b")],
			)?.model?.id,
		).toBe("b");
		expect(
			resolveChecker({}, by("ju"), [ju], [m("anthropic/claude-opus-5-6")]),
		).toBeUndefined();
	});
});
