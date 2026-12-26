/** 保存一个对话密钥，`SecretPasteDialog` 的 `save`：主输入框与提问卡共用。 */
import { useQueryClient } from "@tanstack/react-query";
import { useTranslation } from "react-i18next";
import { chatSecretKeys } from "../../api/chat-secret-queries";
import { ApiError, api, unwrap } from "../../api/client";
import { confirmAction } from "../../lib/confirm";
import {
	type ChatSecret,
	type SecretChoice,
	SecretSaveCancelled,
} from "./SecretPasteDialog";

/** 首页没有线程、Space 聊天之类可能没有项目：按调用方给的作用域保存。 */
async function createChatSecret(body: {
	value: string;
	scope: SecretChoice["scope"];
	name?: string;
	projectId?: string;
	threadId?: string;
	label?: string;
	overwrite?: boolean;
}): Promise<{ secret: ChatSecret; reused: boolean }> {
	return unwrap(api.POST("/api/v1/chat-secrets", { body }));
}

/** 同名不同值（409）时问是否覆盖；没同意就撤回（对话框保持打开）。 */
export function useSaveChatSecret({
	threadId,
	projectId,
}: {
	threadId?: string;
	projectId?: string;
}) {
	const { t } = useTranslation();
	const qc = useQueryClient();
	return async (
		value: string,
		choice: SecretChoice,
		label: string | undefined,
	): Promise<{ secret: ChatSecret; reused: boolean }> => {
		const body = {
			value,
			scope: choice.scope,
			...(choice.name ? { name: choice.name } : {}),
			...(projectId ? { projectId } : {}),
			...(choice.scope === "thread" && threadId ? { threadId } : {}),
			...(label ? { label } : {}),
		};
		let r: { secret: ChatSecret; reused: boolean };
		try {
			r = await createChatSecret(body);
		} catch (e) {
			if (!(e instanceof ApiError && e.code === "chat_secret_exists")) throw e;
			const ok = await confirmAction({
				title: t("composerPaste.secret.overwriteTitle", { id: choice.name }),
				body: t("composerPaste.secret.overwriteBody", { id: choice.name }),
				action: t("composerPaste.secret.overwrite"),
				danger: true,
			});
			if (!ok) throw new SecretSaveCancelled();
			r = await createChatSecret({ ...body, overwrite: true });
		}
		if (r.secret.scope !== "thread")
			void qc.invalidateQueries({ queryKey: chatSecretKeys.all });
		return r;
	};
}
