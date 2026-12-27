/** 小头像里的角色：圆形，只有头，不动。 */
import { type ReactNode, useId } from "react";
import { avatarSvg } from "./avatar";
import { characterOf } from "./builtin";
import type { CharacterPack, CharacterState } from "./format";

export function CharacterAvatar({
	character,
	size,
	mood = "idle",
}: {
	/** 自带角色的 id，或一个角色包。 */
	character: string | CharacterPack;
	size: number;
	mood?: CharacterState;
}): ReactNode {
	const id = useId().replace(/\W/g, "");
	const pack = characterOf(character);
	if (!pack) return null;
	return (
		<span
			aria-hidden
			data-testid="character-avatar"
			className="block shrink-0 overflow-hidden rounded-full bg-accent-soft"
			style={{ width: size, height: size }}
			// biome-ignore lint/security/noDangerouslySetInnerHtml: 角色包在保存时由服务端按白名单重写过，自带角色是代码里的常量
			dangerouslySetInnerHTML={{ __html: avatarSvg(pack, size, mood, id) }}
		/>
	);
}
