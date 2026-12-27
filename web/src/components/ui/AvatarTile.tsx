/**
 * 头像方块：agent / 助手 / role / 用户头像共用的渲染——设置里上传的图片、选的单个字形，或各自的默认内容。
 * 缺省是圆角方块（回合头的 D 稿基线）；`shape="circle"` 只用于底栏图标位与助手分区 / 页头的小头像。
 */
import type { CSSProperties, ReactNode } from "react";
import type { Schemas } from "../../api/client";
import { CharacterAvatar } from "../character/CharacterAvatar";
import { mayHaveCharacter } from "../character/LibraryCharacter";

/** 头像：上传的图片、选的字形，或（只有 Bot 有）一个角色。有角色时图片是它的静态小头像。 */
export type Avatar = Schemas["AvatarIdentity"] & { avatarCharacter?: string };

/** 头像归属：写到 `data-avatar-of`，便于测试与截图脚本区分。 */
export type AvatarOf = "agent" | "assistant" | "role" | "user";

export type AvatarShape = "tile" | "circle";

/** 方块底色：agent 侧用强调色浅底；用户用中性色，避免和「需要你」的强调色混淆。 */
const TONE = {
	accent: "bg-accent-soft text-accent-ink",
	neutral: "bg-raised text-muted ring-1 ring-border ring-inset",
} as const;

const RADIUS: Record<AvatarShape, string> = {
	tile: "rounded-md",
	circle: "rounded-full",
};

export function AvatarTile({
	of,
	identity,
	size,
	tone,
	fallback,
	shape = "tile",
}: {
	of: AvatarOf;
	identity: Avatar | undefined;
	size: number;
	tone: keyof typeof TONE;
	/** 未设置时方块里的内容（品牌标、名字首字或图标）。 */
	fallback: ReactNode;
	shape?: AvatarShape;
}): ReactNode {
	const box: CSSProperties = { width: size, height: size };
	// 不认识的角色（服务端比网页新）用它的静态小头像
	if (identity?.avatarCharacter && mayHaveCharacter(identity.avatarCharacter))
		return (
			<span
				aria-hidden
				data-avatar="character"
				data-avatar-of={of}
				data-avatar-shape={shape}
				className={`shrink-0 overflow-hidden ${RADIUS[shape]}`}
				style={box}
			>
				<CharacterAvatar
					character={identity.avatarCharacter}
					size={size}
					round={false}
					fallback={
						identity.avatarImage && (
							<img
								src={identity.avatarImage}
								alt=""
								className="size-full object-cover"
							/>
						)
					}
				/>
			</span>
		);
	if (identity?.avatarImage)
		return (
			<img
				src={identity.avatarImage}
				alt=""
				aria-hidden
				data-avatar="image"
				data-avatar-of={of}
				data-avatar-shape={shape}
				width={size}
				height={size}
				className={`shrink-0 ${RADIUS[shape]} object-cover ring-1 ring-border`}
				style={box}
			/>
		);
	const icon = identity?.avatarIcon;
	return (
		<span
			aria-hidden
			data-avatar={icon ? "icon" : "default"}
			data-avatar-of={of}
			data-avatar-shape={shape}
			className={`inline-grid shrink-0 select-none place-items-center overflow-hidden ${RADIUS[shape]} leading-none ${TONE[tone]}`}
			style={icon ? { ...box, fontSize: Math.round(size * 0.66) } : box}
		>
			{icon || fallback}
		</span>
	);
}
