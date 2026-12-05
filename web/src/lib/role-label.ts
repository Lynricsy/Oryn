import i18n from "../i18n";
import {
	BUILTIN_ROLE_NAMES,
	type BuiltinRole,
	type RoleSlot,
} from "./model-roles";

/** 角色显示名：内置角色且没被用户改名时本地化，其余（自定义角色、改过名的）原样显示。 */
export function roleLabel(slot: Pick<RoleSlot, "id" | "name">): string {
	return Object.hasOwn(BUILTIN_ROLE_NAMES, slot.id) &&
		BUILTIN_ROLE_NAMES[slot.id as BuiltinRole] === slot.name
		? i18n.t(`roles.names.${slot.id as BuiltinRole}`)
		: slot.name;
}
