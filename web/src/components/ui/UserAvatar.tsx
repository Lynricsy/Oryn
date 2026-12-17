/**
 * 用户头像：设置里上传的图片或选的单个字形；未设置时是中性色方块，
 * 有 git 身份名字就放名字首字，否则放 User 图标。用户回合起点与侧栏页脚使用。
 * 分享页（只读转录上下文）不读站内设置，只用匿名身份接口给的 `userFace`，未设时是 User 图标。
 */
import { type ReactNode, useContext } from "react";
import { useIdentity } from "../../api/identity-queries";
import { useGitIdentity } from "../../api/queries";
import { TranscriptContext } from "../transcript/context";
import { AvatarTile } from "./AvatarTile";
import { firstGrapheme } from "./data";
import { Icon } from "./icons";

export function UserAvatar({ size = 20 }: { size?: number }): ReactNode {
	const ctx = useContext(TranscriptContext);
	const share = ctx?.readOnly === true;
	// 分享页不读站内设置：查询照常挂上（hook 顺序固定）但不发请求
	const { data, isPending } = useIdentity("user", !share);
	if (share)
		return (
			<AvatarTile
				of="user"
				identity={ctx?.userFace}
				size={size}
				tone="neutral"
				fallback={<Icon name="user" size={Math.round(size * 0.65)} />}
			/>
		);
	return (
		<AvatarTile
			of="user"
			identity={data}
			size={size}
			tone="neutral"
			// 头像设置还没读到时先留空：设置了头像的用户不必去读 git 身份
			fallback={isPending ? null : <DefaultGlyph size={size} />}
		/>
	);
}

/** 默认头像的内容；git 身份只在这里读，设置了头像时不发请求。 */
function DefaultGlyph({ size }: { size: number }): ReactNode {
	const name = useGitIdentity().data?.identity?.name.trim();
	return name ? (
		<span
			className="font-semibold"
			style={{ fontSize: Math.round(size * 0.5) }}
		>
			{firstGrapheme(name)}
		</span>
	) : (
		<Icon name="user" size={Math.round(size * 0.65)} />
	);
}
