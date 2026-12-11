/**
 * Core 内部地址（M51）：`[文字](agent://…)`、`issue://`、`pr://`、`session://`、`git://`、`mcp://`、`ssh://`，同输入框 `@` 提及。
 * 图标、短标签与配色复用用户气泡的提及药丸（`lib/user-tokens` 的 `mentionView`）；agent 写了链接文字时以它为标签。
 * 独占一段时是同色的卡片（标签 + 完整地址）。PR / issue 能推出网页地址时可点（新窗口），其余不可点；不发数据请求。
 * Core 不认的地址按普通链接文字显示（不可点）。
 */
import { type ReactNode, useContext } from "react";
import { mentionView } from "../../lib/user-tokens";
import { TokenEnvContext } from "../transcript/token-env";
import { Icon } from "../ui/icons";
import { CARD_ACTION, RefCard, RefPill } from "./RefParts";

export function CoreRef({
	url,
	text,
	solo,
}: {
	url: string;
	text: string;
	solo: boolean;
}): ReactNode {
	const env = useContext(TokenEnvContext);
	const view = mentionView(url, env.repo, env.labels, env.threadTitle);
	if (!view)
		return (
			<span className="md-ref-text" title={url}>
				{text || url}
			</span>
		);
	if (solo)
		return (
			<RefCard
				marker="core"
				g={{ glyph: view.glyph }}
				title={text || view.label}
				detail={url}
				hint={url}
				tone="mention"
				category={view.category}
				actions={
					view.href ? (
						<a
							className={CARD_ACTION}
							href={view.href}
							target="_blank"
							rel="noopener noreferrer"
							aria-label={view.href}
							title={view.href}
						>
							<Icon name="external" size={13} />
						</a>
					) : undefined
				}
			/>
		);
	return (
		<RefPill
			marker="core"
			g={{ glyph: view.glyph }}
			label={text || view.label}
			title={url}
			tone="mention"
			category={view.category}
			href={view.href}
		/>
	);
}
