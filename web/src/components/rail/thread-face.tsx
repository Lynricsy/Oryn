/**
 * 派出去的线程是谁在做：先用派线程时指定的 agent，再用对话里选的 role（只按来源记录，不从模型反推），
 * 都没有就是默认 Agent。头像用设置里那一份，没设过用内置字形。
 */
import { type ReactNode, useMemo } from "react";
import { useTranslation } from "react-i18next";
import type { Schemas, Thread } from "../../api/client";
import {
	agentFace,
	useAgentAvatars,
	useIdentity,
	useRoleIdentities,
} from "../../api/identity-queries";
import { BUILTIN_ROLE_NAMES, type BuiltinRole } from "../../lib/model-roles";
import { roleLabel } from "../../lib/role-label";
import { siteRoleFaces } from "../../lib/turn-role";
import { IdentityAvatar } from "../ui/IdentityAvatar";
import { type RailState, StateBadge } from "./parts";

type Who = Pick<Thread, "agentRole" | "modelRole" | "modelRoleAlias">;

export interface ThreadFaceInfo {
	name: string;
	identity: Schemas["AvatarIdentity"] | undefined;
	glyph: string | undefined;
	of: "agent" | "role";
	/** 主人给 role 起的名字；用内置叫法时没有 */
	custom?: string;
}

/**
 * 谁做的 → 名字与头像。线程列表、右侧栏与仓库各页都用它，同一条线程在哪里都是同一个人。
 * agent 叫 `default` 就是没有指定。role 自己没设头像时用它指向的别名的，再没有用内置字形；都没有时是默认 Agent 的头像、role 自己的名字。
 * `agents=false` 时不去取 agent 的头像列表。
 */
export function useFaceOf(agents = true): (who: Who) => ThreadFaceInfo {
	const { t } = useTranslation();
	const agentList = useAgentAvatars(agents).data;
	const roles = useRoleIdentities().data?.roles;
	const fallback = useIdentity("agent").data;
	return useMemo(() => {
		const faces = siteRoleFaces(roles);
		const named = (role: string) => roles?.find((r) => r.role === role)?.name;
		const label = (role: string) =>
			roleLabel({
				id: role,
				name:
					named(role) ??
					(Object.hasOwn(BUILTIN_ROLE_NAMES, role)
						? BUILTIN_ROLE_NAMES[role as BuiltinRole]
						: role),
			});
		return (who) => {
			const agent = agentOf(who);
			if (agent) {
				const own = agentFace(agentList, agent);
				return {
					name: agent,
					identity: own.face,
					glyph: own.glyph,
					of: "agent",
				};
			}
			const keys = [who.modelRole, who.modelRoleAlias].filter(
				(k): k is string => !!k,
			);
			const pick = (custom: boolean) =>
				keys
					.map((k) =>
						faces.find(
							(f) =>
								f.key === k &&
								(custom ? !!(f.avatarIcon || f.avatarImage) : !!f.glyph),
						),
					)
					.find((f) => f !== undefined);
			const face = pick(true) ?? pick(false);
			if (face)
				return {
					name: label(face.role),
					identity: face,
					glyph: face.glyph,
					of: "role",
					custom: named(face.role),
				};
			return {
				name: keys[0] ? label(keys[0]) : fallback?.name || t("rail.agent"),
				identity: fallback,
				glyph: undefined,
				of: "agent",
				...(keys[0] ? { custom: named(keys[0]) } : {}),
			};
		};
	}, [agentList, roles, fallback, t]);
}

/** 派线程时指定的 agent；`default` 就是没有指定。 */
export const agentOf = (who: Who | undefined): string =>
	who?.agentRole && who.agentRole !== "default" ? who.agentRole : "";

export function useThreadFace(thread: Who | undefined): ThreadFaceInfo {
	return useFaceOf(agentOf(thread) !== "")(thread ?? {});
}

export function ThreadFace({
	thread,
	size,
	state,
}: {
	thread: Who | undefined;
	size: number;
	/** 右下角的状态 */
	state?: RailState;
}): ReactNode {
	const face = useThreadFace(thread);
	return (
		<span className="rail-pic rail-face rounded-xs" title={face.name}>
			<IdentityAvatar
				identity={face.identity}
				of={face.of}
				size={size}
				{...(face.glyph ? { glyph: face.glyph } : {})}
			/>
			{state && <StateBadge state={state} />}
		</span>
	);
}
