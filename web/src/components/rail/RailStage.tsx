/**
 * 台面：背景、站在台沿上的形象，单个 Bot 时两侧是正在干活的 agent。
 *
 * 形象用 Bot 自己的头像：图片装进相框，emoji 直接站着，选了角色的是会动的角色；没设过的专职 Bot 用默认标记。状态画在外圈和旁边的气泡上。
 * 台面上不叠毛玻璃：动着的形象会让整页的毛玻璃一起重画。
 */
import type { ReactNode } from "react";
import { useBotIdentity } from "../../api/identity-queries";
import { PRIMARY_BOT_ID } from "../../lib/bots";
import { CharacterStage } from "../character/CharacterStage";
import { mayHaveCharacter } from "../character/LibraryCharacter";
import { AssistantAvatar } from "../ui/IdentityAvatar";

export type Mood = "idle" | "run" | "wait" | "err";

export interface StageCast {
	botId: string;
	mood: Mood;
	/** 给了就能点（群聊里看成员） */
	label?: string;
	onClick?: () => void;
}

export interface StageCrew {
	id: string;
	title: string;
	live: string;
	mood: Exclude<Mood, "idle">;
	face: ReactNode;
	onClick: () => void;
}

const EMOJI = /\p{Extended_Pictographic}/u;

function Bubble({ mood, small }: { mood: Mood; small?: boolean }): ReactNode {
	if (mood === "idle") return null;
	return (
		<span
			aria-hidden
			className="rail-bubble"
			data-mood={mood}
			data-small={small ? "" : undefined}
		>
			{mood === "run" ? (
				<>
					<i />
					<i />
					<i />
				</>
			) : mood === "err" ? (
				"!"
			) : (
				"?"
			)}
		</span>
	);
}

function Portrait({
	botId,
	mood,
	size,
	still,
	poke,
}: {
	botId: string;
	mood: Mood;
	size: number;
	/** 停在当前姿势 */
	still: boolean;
	/** 点它有反应 */
	poke: boolean;
}): ReactNode {
	const { avatar } = useBotIdentity(botId);
	const icon = avatar?.avatarIcon;
	const image = avatar?.avatarImage;
	const free = !image && icon !== undefined && EMOJI.test(icon);
	const portrait = (
		<span
			className="rail-portrait"
			data-mood={mood}
			data-free={free ? "" : undefined}
			data-default={!image && !icon ? "" : undefined}
		>
			<span className="rail-portrait-in">
				{image ? (
					<img src={image} alt="" draggable={false} />
				) : icon ? (
					<span aria-hidden>{icon}</span>
				) : (
					<AssistantAvatar botId={botId} size={size} shape="tile" />
				)}
			</span>
			{!free && (
				<svg
					className="rail-portrait-ring"
					viewBox="0 0 100 100"
					aria-hidden="true"
				>
					<rect
						x="1.4"
						y="1.4"
						width="97.2"
						height="97.2"
						rx="31"
						pathLength={100}
					/>
				</svg>
			)}
		</span>
	);
	if (!avatar.avatarCharacter || !mayHaveCharacter(avatar.avatarCharacter))
		return portrait;
	return (
		<span className="rail-figure">
			<CharacterStage
				character={avatar.avatarCharacter}
				state={mood}
				paused={still}
				poke={poke}
				fallback={portrait}
			/>
		</span>
	);
}

function Glow({ botId }: { botId: string }): ReactNode {
	const { avatar } = useBotIdentity(botId);
	const image = avatar.avatarCharacter ? undefined : avatar.avatarImage;
	return image ? <img className="rail-stage-glow" src={image} alt="" /> : null;
}

function Perch({ crew }: { crew: StageCrew }): ReactNode {
	return (
		<button
			type="button"
			className="rail-perch"
			data-perch={crew.id}
			aria-label={`${crew.title} · ${crew.live}`}
			title={`${crew.title}\n${crew.live}`}
			onClick={crew.onClick}
		>
			<Bubble mood={crew.mood} small />
			{crew.face}
		</button>
	);
}

export function RailStage({
	cast,
	crew = [],
	still,
}: {
	cast: readonly StageCast[];
	crew?: readonly StageCrew[];
	/** 滚动和收起时停掉循环动作 */
	still: boolean;
}): ReactNode {
	const solo = cast.length === 1;
	return (
		<div
			className="rail-stage"
			data-n={cast.length}
			data-still={still ? "" : undefined}
		>
			<div className="rail-stage-sky" />
			{solo && <Glow botId={cast[0]?.botId ?? PRIMARY_BOT_ID} />}
			<div className="rail-stage-dots" />
			<div className="rail-cast">
				{cast.map((c) => {
					const art = (
						<>
							<Bubble mood={c.mood} />
							<Portrait
								botId={c.botId}
								mood={c.mood}
								size={solo ? 150 : 68}
								still={still}
								poke={solo && !c.onClick}
							/>
						</>
					);
					return c.onClick ? (
						<button
							key={c.botId}
							type="button"
							className="rail-one"
							data-cast={c.botId}
							aria-label={c.label}
							title={c.label}
							onClick={c.onClick}
						>
							{art}
						</button>
					) : (
						<div key={c.botId} className="rail-one" data-cast={c.botId}>
							{art}
						</div>
					);
				})}
			</div>
			<div className="rail-stage-ledge" />
			{solo &&
				(["left", "right"] as const).map((side, k) => (
					<div key={side} className="rail-stage-side" data-side={side}>
						{crew
							.filter((_, i) => i % 2 === k)
							.map((c) => (
								<Perch key={c.id} crew={c} />
							))}
					</div>
				))}
		</div>
	);
}
