/**
 * 派出去的线程是谁在做：先用派线程时指定的 agent，再用对话里选的 role（只按来源记录，不从模型反推），
 * 都没有就是默认 Agent。头像用设置里那一份，没设过用内置字形。
 */
import { type ReactNode, useMemo } from "react";
import { useTranslation } from "react-i18next";
import type { Schemas, Thread } from "../../api/client";
import {
	useAgentFace,
	useIdentity,
	useRoleIdentities,
} from "../../api/identity-queries";
import { BUILTIN_ROLE_NAMES, type BuiltinRole } from "../../lib/model-roles";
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

export function useThreadFace(thread: Who | undefined): ThreadFaceInfo {
	const { t } = useTranslation();
	const agent = thread?.agentRole ?? "";
	const agentFace = useAgentFace(agent, agent !== "");
	const roles = useRoleIdentities().data?.roles;
	const fallback = useIdentity("agent").data;
	const role = thread?.modelRole;
	const alias = thread?.modelRoleAlias;
	const face = useMemo(() => {
		const keys = [role, alias].filter((k): k is string => !!k);
		if (keys.length === 0) return;
		const faces = siteRoleFaces(roles);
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
		return pick(true) ?? pick(false);
	}, [roles, role, alias]);
	if (agent)
		return {
			name: agent,
			identity: agentFace.face,
			glyph: agentFace.glyph,
			of: "agent",
		};
	if (face)
		return {
			name:
				face.name ||
				(Object.hasOwn(BUILTIN_ROLE_NAMES, face.role)
					? t(`roles.names.${face.role as BuiltinRole}`)
					: face.role),
			identity: face,
			glyph: face.glyph,
			of: "role",
			custom: face.name,
		};
	return {
		name: fallback?.name || t("rail.agent"),
		identity: fallback,
		glyph: undefined,
		of: "agent",
	};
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
