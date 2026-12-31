/** 子 agent 的头像，方块加右下角的状态，和 Bot 侧栏里派出的线程同一种画法。头像按 agent 定义取。 */
import type { ReactNode } from "react";
import { useAgentFace } from "../../api/identity-queries";
import { type RailState, StateBadge } from "../rail/parts";
import "../rail/rail.css";
import type { AgentVisualState } from "../ui/AgentStatusAvatar";
import { IdentityAvatar } from "../ui/IdentityAvatar";

const BADGE: Partial<Record<AgentVisualState, RailState>> = {
	running: "run",
	done: "done",
	failed: "err",
	aborted: "stopped",
};

export function SubagentFace({
	agent,
	size,
	state,
	title = agent,
}: {
	agent: string;
	size: number;
	state?: AgentVisualState;
	title?: string;
}): ReactNode {
	const { face, glyph } = useAgentFace(agent);
	const badge = state && BADGE[state];
	return (
		<span
			role="img"
			aria-label={title}
			title={title}
			data-state={state}
			className="rail-pic rail-face rounded-xs"
		>
			<IdentityAvatar identity={face} of="agent" size={size} glyph={glyph} />
			{badge && <StateBadge state={badge} />}
		</span>
	);
}
