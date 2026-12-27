/** 小头像里的角色：只有头，不动。 */
import { type ReactNode, useId, useState } from "react";
import { avatarSvg, EDGE_MAX } from "./avatar";
import { type Character, type CharacterState, SMALL_AVATAR } from "./format";
import { WithCharacter } from "./LibraryCharacter";
import { isOwnImage } from "./layered/load";

interface Look {
	size: number;
	mood?: CharacterState;
	/** 不裁成圆形：外面已经有方形的框。 */
	round?: boolean;
}

export function CharacterAvatar({
	character,
	fallback = null,
	...look
}: Look & {
	/** 角色 id，或一个角色包。 */
	character: string | Character;
	/** 没有这个角色、还没取到、图片取不下来时放什么。 */
	fallback?: ReactNode;
}): ReactNode {
	return (
		<WithCharacter character={character} fallback={fallback}>
			{(pack) => <Head pack={pack} fallback={fallback} {...look} />}
		</WithCharacter>
	);
}

function Head({
	pack,
	size,
	mood = "idle",
	round = true,
	fallback,
}: Look & { pack: Character; fallback: ReactNode }): ReactNode {
	const [broken, setBroken] = useState<string>();
	const id = useId().replace(/\W/g, "");
	const shell = {
		"aria-hidden": true,
		"data-testid": "character-avatar",
		className: `block shrink-0 overflow-hidden bg-accent-soft ${round ? "rounded-full" : ""}`,
		style: { width: size, height: size },
	} as const;
	if (pack.v === 2) {
		// 图层角色的小头像是现成的图片，表情不变
		const { small = "", head = "" } = pack.avatar ?? {};
		const src = (size <= SMALL_AVATAR ? [small, head] : [head, small]).find(
			isOwnImage,
		);
		if (src !== undefined && src === broken) return fallback;
		return (
			<span {...shell}>
				{src && (
					<img
						src={src}
						alt=""
						draggable={false}
						onError={() => setBroken(src)}
						className={
							size <= EDGE_MAX ? "ch-edge-img block" : "block size-full"
						}
					/>
				)}
			</span>
		);
	}
	return (
		<span
			{...shell}
			// biome-ignore lint/security/noDangerouslySetInnerHtml: 只有自带角色走这里，是代码里的常量；角色库里的都是图层角色，矢量也当图片加载
			dangerouslySetInnerHTML={{ __html: avatarSvg(pack, size, mood, id) }}
		/>
	);
}
