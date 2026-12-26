/** 小头像里的角色：只有头，不动。 */
import { type ReactNode, useId } from "react";
import { avatarSvg } from "./avatar";
import { characterOf } from "./builtin";
import type { CharacterPack, CharacterState } from "./format";

export function CharacterAvatar({
	character,
	size,
	mood = "idle",
	round = true,
}: {
	/** 自带角色的 id，或一个角色包。 */
	character: string | CharacterPack;
	size: number;
	mood?: CharacterState;
	/** 不裁成圆形：外面已经有方形的框。 */
	round?: boolean;
}): ReactNode {
	const id = useId().replace(/\W/g, "");
	const pack = characterOf(character);
	if (!pack) return null;
	return (
		<span
			aria-hidden
			data-testid="character-avatar"
			className={`block shrink-0 overflow-hidden bg-accent-soft ${round ? "rounded-full" : ""}`}
			style={{ width: size, height: size }}
			// biome-ignore lint/security/noDangerouslySetInnerHtml: 角色包在保存时由服务端按白名单重写过，自带角色是代码里的常量
			dangerouslySetInnerHTML={{ __html: avatarSvg(pack, size, mood, id) }}
		/>
	);
}
