/**
 * Files 标签顶部的一行：打开的文件从哪里来。从终端来的给「返回终端」（回到原来的终端与日志行）；
 * 从某个提交的搜索结果来的说明这里显示的是当前工作区的版本。
 */
import type { ReactNode } from "react";
import { useTranslation } from "react-i18next";
import { terminalHub } from "../../state/terminals";
import { uiStore, useUi } from "../../state/ui";
import { Icon } from "../ui/icons";
import { Button, IconButton } from "../ui/primitives";

/** 提交 sha 显示前 10 位，分支与标签名原样。 */
export function shortRef(ref: string): string {
	return /^[0-9a-f]{11,64}$/i.test(ref) ? ref.slice(0, 10) : ref;
}

export function FileOriginBar({ threadId }: { threadId: string }): ReactNode {
	const { t } = useTranslation();
	const origin = useUi((s) => s.fileOrigin[threadId]);
	if (!origin) return null;
	const { terminal, commit } = origin;
	const back = () => {
		if (!terminal) return;
		if (terminal.view)
			terminalHub.keepView(threadId, terminal.id, terminal.view);
		terminalHub.activate(threadId, terminal.id);
		uiStore.getState().clearFileOrigin(threadId);
		uiStore.getState().openPanel("terminal");
	};
	return (
		<div className="flex shrink-0 items-center gap-2 bg-raised py-1 pr-1 pl-2 text-muted text-xs">
			{terminal && (
				<Button size="sm" variant="ghost" icon="back" onClick={back}>
					{t("contentSearch.backToTerminal")}
				</Button>
			)}
			{commit && (
				<p className="flex min-w-0 flex-1 items-start gap-1.5 py-0.5 pl-1">
					<Icon name="info" size={13} className="mt-0.5 shrink-0" />
					<span className="min-w-0 break-words">
						{t("contentSearch.workspaceVersion", { ref: shortRef(commit) })}
					</span>
				</p>
			)}
			<IconButton
				icon="close"
				size={12}
				box="sm"
				className="ml-auto"
				label={t("common.dismiss")}
				onClick={() => uiStore.getState().clearFileOrigin(threadId)}
			/>
		</div>
	);
}
