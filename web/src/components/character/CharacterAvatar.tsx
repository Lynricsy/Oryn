/** 小头像里的角色：只有头，不动。 */
import { type ReactNode, useId } from "react";
import { avatarSvg, EDGE_MAX } from "./avatar";
import { characterOf } from "./builtin";
import { type Character, type CharacterState, SMALL_AVATAR } from "./format";
import { isOwnImage } from "./layered/load";

export function CharacterAvatar({
	character,
	size,
	mood = "idle",
	round = true,
}: {
	/** 自带角色的 id，或一个角色包。 */
	character: string | Character;
	size: number;
	mood?: CharacterState;
	/** 不裁成圆形：外面已经有方形的框。 */
	round?: boolean;
}): ReactNode {
	const id = useId().replace(/\W/g, "");
	const pack = characterOf(character);
	if (!pack) return null;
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
		return (
			<span {...shell}>
				{src && (
					<img
						src={src}
						alt=""
						draggable={false}
						className={`block size-full ${size <= EDGE_MAX ? "ch-edge-img" : ""}`}
					/>
				)}
			</span>
		);
	}
	return (
		<span
			{...shell}
			// biome-ignore lint/security/noDangerouslySetInnerHtml: 角色包在保存时由服务端按白名单重写过，自带角色是代码里的常量
			dangerouslySetInnerHTML={{ __html: avatarSvg(pack, size, mood, id) }}
		/>
	);
}
