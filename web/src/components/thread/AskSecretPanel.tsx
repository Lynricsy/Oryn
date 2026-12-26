/**
 * 提问卡里「插入密钥」：列出已存的密钥，点一个就把引用写进刚才的输入框；「新建密钥…」是主输入框的同一个面板。
 * 只经手引用，明文只在新建面板里、直接交给控制面加密保存。
 */
import { type ReactNode, useState } from "react";
import { useTranslation } from "react-i18next";
import { useChatSecrets } from "../../api/chat-secret-queries";
import {
	ComposerPrompt,
	PROMPT_OPTION,
	PROMPT_OPTION_IDLE,
} from "../composer/ComposerPrompt";
import { SecretPasteDialog } from "../composer/SecretPasteDialog";
import { useSaveChatSecret } from "../composer/useSaveChatSecret";
import { Icon } from "../ui/icons";
import { Button } from "../ui/primitives";
import { LoadError, Skeleton } from "../ui/QueryState";

export function AskSecretPanel({
	threadId,
	projectId,
	prefill,
	onDone,
}: {
	threadId: string;
	projectId?: string;
	/** 密码框里已经手填的内容：新建时直接用它 */
	prefill?: string;
	/** 选中的密钥 id；取消时为 null */
	onDone: (id: string | null) => void;
}): ReactNode {
	const { t } = useTranslation();
	const query = useChatSecrets(projectId);
	const save = useSaveChatSecret({ threadId, projectId });
	const [creating, setCreating] = useState(false);
	if (creating)
		return (
			<SecretPasteDialog
				request={{ mode: "manual", prefill }}
				projectAvailable={projectId !== undefined}
				save={save}
				finish={(out) => {
					if (out?.kind === "saved") onDone(out.secret.id);
					else setCreating(false);
				}}
			/>
		);
	const all = query.data?.secrets ?? [];
	// 同名时服务端取项目的那个，全局的不列（同 `@` 菜单）
	const secrets = all.filter(
		(s) =>
			s.scope === "project" ||
			!all.some((x) => x.scope === "project" && x.id === s.id),
	);
	return (
		<ComposerPrompt
			icon="key"
			warn
			title={t("composerPaste.secret.insertTitle")}
			testId="ask-secret-panel"
			dismissLabel={t("common.cancel")}
			onDismiss={() => onDone(null)}
			footer={
				<Button
					size="sm"
					variant={secrets.length > 0 ? "secondary" : "primary"}
					icon="plus"
					onClick={() => setCreating(true)}
				>
					{t("mentions.createSecret")}
				</Button>
			}
		>
			<div className="flex flex-col gap-1.5">
				{query.isPending && <Skeleton variant="text" />}
				<LoadError query={query} />
				{query.isSuccess && secrets.length === 0 && (
					<p className="text-muted text-sm">{t("ui.noSavedSecrets")}</p>
				)}
				{secrets.map((s) => (
					<button
						key={`${s.scope}:${s.id}`}
						type="button"
						className={`flex min-w-0 items-center gap-2.5 ${PROMPT_OPTION} ${PROMPT_OPTION_IDLE}`}
						onClick={() => onDone(s.id)}
					>
						<Icon name="key" size={13} className="shrink-0 text-muted" />
						<span className="min-w-0 flex-1 truncate font-mono text-fg">
							{s.id}
						</span>
						<span className="shrink-0 text-muted text-xs">
							{t(`mentions.secretScope.${s.scope}`)}
						</span>
					</button>
				))}
			</div>
		</ComposerPrompt>
	);
}
