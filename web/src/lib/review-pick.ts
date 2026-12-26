/** 「做完换人查」选谁来查：和做的那个是不是同一个人，缺省选谁。 */
import type { RoleOption } from "../components/composer/RoleCapsule";
import { type Brand, modelBrand } from "./model-brand";
import type { PickerModel } from "./model-picker";
import type { ModelRef } from "./model-roles";
import type { Who } from "./review";

/** 选了谁来查；角色与模型都没有 = 自动挑一个。 */
export interface ReviewPick {
	role?: string;
	model?: ModelRef;
	thinking?: string;
	/** 重点查什么 */
	focus?: string;
}

/** 新对话的设置：选了谁会一直记着，关掉再打开还是它。 */
export type ReviewChoice = ReviewPick & { on: boolean };

/** 谁在做，和它用的模型 */
export interface Doer {
	who: Who;
	model?: ModelRef;
}

export type Clash =
	| { kind: "self" }
	| { kind: "alias" }
	/** 换了个名字，背后是同一个模型 */
	| { kind: "model" };

/** 同一个模型可以从不同的服务来，只比 id 的末段。 */
const bare = (m: ModelRef): string =>
	(m.id.split("/").at(-1) ?? m.id).toLowerCase();

const root = (roles: readonly RoleOption[], role: string): string =>
	roles.find((r) => r.role === role)?.alias?.role ?? role;

export function clashOf(
	doer: Doer,
	roles: readonly RoleOption[],
	c: { role?: string; model?: ModelRef },
): Clash | undefined {
	if (c.role && doer.who.role) {
		if (c.role === doer.who.role) return { kind: "self" };
		if (root(roles, c.role) === root(roles, doer.who.role))
			return { kind: "alias" };
	}
	const model =
		c.model ?? (c.role && roles.find((r) => r.role === c.role)?.model);
	return model && doer.model && bare(model) === bare(doer.model)
		? { kind: "model" }
		: undefined;
}

const brandOf = (m: ModelRef): Brand | null => modelBrand(m.id, m.provider);

/**
 * 实际由谁来查：选过且没撞上的照选的；否则按角色顺序挑第一个别家模型的，没有别家的就挑第一个不同模型的，
 * 角色都不行时从模型里挑。`skip` 是刚没查成的那个模型。
 */
export function resolveChecker(
	pick: ReviewPick,
	doer: Doer,
	roles: readonly RoleOption[],
	models: readonly PickerModel[],
	skip?: ModelRef,
): Pick<ReviewPick, "role" | "model"> | undefined {
	const free = (c: { role?: string; model?: ModelRef }) =>
		!clashOf(doer, roles, c);
	if ((pick.role || pick.model) && free(pick))
		return pick.role ? { role: pick.role } : { model: pick.model };
	const usable = (m: ModelRef) => !skip || bare(m) !== bare(skip);
	const mine = doer.model && brandOf(doer.model);
	const byRole = roles.filter(
		(r) => r.model && usable(r.model) && free({ role: r.role }),
	);
	const role =
		byRole.find((r) => r.model && brandOf(r.model) !== mine) ?? byRole[0];
	// 别名写成它指向的那个
	if (role) return { role: role.alias?.role ?? role.role };
	const rest = models.filter(
		(m) => !m.unavailable && usable(m) && free({ model: m }),
	);
	const model = rest.find((m) => brandOf(m) !== mine) ?? rest[0];
	return (
		model && {
			model: { provider: model.provider, id: model.id, name: model.name },
		}
	);
}

/** 写进请求的样子。 */
export function reviewBody(
	pick: ReviewPick,
	checker: Pick<ReviewPick, "role" | "model">,
) {
	return {
		...(checker.role
			? { role: checker.role }
			: checker.model && {
					model: { provider: checker.model.provider, id: checker.model.id },
				}),
		...(pick.thinking ? { thinkingLevel: pick.thinking } : {}),
		focus: pick.focus?.trim() ?? "",
	};
}
