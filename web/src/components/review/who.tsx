/**
 * 谁做、谁查：头像与名字。规则同回合头（`lib/turn-role.ts`）：自己设的头像 → 它指向的那个 role 设的头像 → 内置 role 的默认字形 →
 * 默认 Agent 头像。没有头像的自建 role 也写名字。直接选的模型画模型图标，不套 role。
 */
import { type ReactNode, useCallback } from "react";
import { useTranslation } from "react-i18next";
import {
	agentFace,
	useAgentAvatars,
	useIdentity,
	useRoleIdentities,
} from "../../api/identity-queries";
import { roleDefaultGlyph } from "../../lib/avatar-defaults";
import { BUILTIN_ROLE_NAMES, type BuiltinRole } from "../../lib/model-roles";
import type { Who } from "../../lib/review";
import { modelLabel } from "../transcript/model-label";
import {
	AgentRing,
	type AgentVisualState,
	RING_PAD,
} from "../ui/AgentStatusAvatar";
import type { AvatarShape } from "../ui/AvatarTile";
import { IdentityAvatar } from "../ui/IdentityAvatar";
import { Icon, type IconName } from "../ui/icons";
import { ModelLogo } from "../ui/ModelLogo";

type Identity = { avatarIcon?: string; avatarImage?: string };

export interface Face {
	/** 接在汉字前的名字：西文结尾时带一个空格 */
	name: string;
	/** 悬停提示：名字，和背后的模型 */
	tip: string;
	kind: "agent" | "role" | "model";
	identity?: Identity;
	glyph?: string;
	model?: { id: string; provider: string };
}

const custom = (i: Identity | undefined): Identity | undefined =>
	i && (i.avatarIcon || i.avatarImage) ? i : undefined;

function splitModel(selector: string) {
	const at = selector.indexOf("/");
	return { provider: selector.slice(0, at), id: selector.slice(at + 1) };
}

/** 汉字接在西文名字后面时留一个空格。 */
export const joinable = (name: string): string =>
	/[A-Za-z0-9]$/.test(name) ? `${name} ` : name;

/** 解析「谁」的头像和名字；查询没到时先给名字和默认头像。 */
export function useFaceOf(): (who: Who) => Face {
	const { t } = useTranslation();
	const roles = useRoleIdentities().data?.roles;
	const agents = useAgentAvatars().data;
	const own = useIdentity("agent").data;
	return useCallback(
		(who: Who): Face => {
			const model = who.model ? splitModel(who.model) : undefined;
			const label = model && modelLabel(model);
			const withModel = (name: string) =>
				label ? `${name} · ${label.full}` : name;
			if (who.agent) {
				const f = agentFace(agents, who.agent);
				return {
					name: who.agent,
					tip: withModel(who.agent),
					kind: "agent",
					identity: f.face,
					glyph: f.glyph,
				};
			}
			if (!who.role && model && label)
				return { name: label.short, tip: label.full, kind: "model", model };
			const nameOf = (role: string) =>
				roles?.find((r) => r.role === role)?.name ||
				(Object.hasOwn(BUILTIN_ROLE_NAMES, role)
					? t(`roles.names.${role as BuiltinRole}`)
					: role);
			const keys = [who.role, who.alias].filter((k): k is string => !!k);
			const agent = custom({
				avatarIcon: own?.avatarIcon,
				avatarImage: own?.avatarImage,
			});
			for (const key of keys) {
				const identity = custom(roles?.find((r) => r.role === key));
				if (identity)
					return {
						name: nameOf(key),
						tip: withModel(nameOf(key)),
						kind: "role",
						identity,
					};
			}
			for (const key of keys) {
				const glyph = roleDefaultGlyph(key);
				if (glyph)
					return {
						name: nameOf(key),
						tip: withModel(nameOf(key)),
						kind: "role",
						glyph,
					};
			}
			const name = who.role ? nameOf(who.role) : own?.name?.trim() || "Agent";
			return { name, tip: withModel(name), kind: "agent", identity: agent };
		},
		[roles, agents, own, t],
	);
}

export function WhoFace({
	face,
	size,
	shape = "circle",
}: {
	face: Face;
	size: number;
	shape?: AvatarShape;
}): ReactNode {
	if (face.kind === "model" && face.model)
		return (
			<span
				aria-hidden
				data-avatar="model"
				className={`inline-grid shrink-0 place-items-center bg-raised text-fg ring-1 ring-border ring-inset ${shape === "tile" ? "rounded-md" : "rounded-full"}`}
				style={{ width: size, height: size }}
			>
				<ModelLogo
					model={face.model.id}
					provider={face.model.provider}
					size={Math.round(size * 0.56)}
				/>
			</span>
		);
	return (
		<IdentityAvatar
			identity={face.identity}
			of={face.kind === "role" ? "role" : "agent"}
			glyph={face.glyph}
			size={size}
			shape={shape}
		/>
	);
}

export type Mood = "ok" | "back" | "alert" | "err";

const CAUTION = "bg-warn text-[oklch(0.25_0.05_78)]";
const MOOD: Record<Mood, { icon: IconName; className: string }> = {
	ok: { icon: "check", className: "bg-ok text-raised" },
	back: { icon: "undo", className: CAUTION },
	alert: { icon: "alert", className: CAUTION },
	err: { icon: "close", className: "bg-err text-raised" },
};

/** 头像加外圈与右下角标，画法同子 agent 的状态头像（`AgentStatusAvatar`），多一种「退回」；轮不到它时变淡。 */
export function MoodFace({
	face,
	size,
	mood,
	ring,
	dim = false,
}: {
	face: Face;
	size: number;
	mood?: Mood;
	ring?: AgentVisualState;
	dim?: boolean;
}): ReactNode {
	const badge = mood && MOOD[mood];
	const box = size + RING_PAD * 2;
	const k = Math.max(9, Math.round(size * (size > 30 ? 0.38 : 0.45)));
	return (
		<span
			title={face.tip}
			data-mood={mood}
			data-ring-state={ring}
			className="relative inline-grid shrink-0 place-items-center"
			style={{ width: box, height: box }}
		>
			{ring && <AgentRing state={ring} box={box} />}
			<span
				className={`inline-flex transition-[opacity,filter] duration-300 ${dim ? "opacity-60 grayscale-[.45]" : ""}`}
			>
				<WhoFace face={face} size={size} />
			</span>
			{badge && (
				<span
					aria-hidden
					className={`absolute right-0 bottom-0 inline-grid place-items-center rounded-full ring-2 ring-raised ${badge.className}`}
					style={{ width: k, height: k }}
				>
					<Icon name={badge.icon} size={Math.round(k * 0.7)} weight="bold" />
				</span>
			)}
		</span>
	);
}
