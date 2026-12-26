/**
 * 对话密钥（`@s:`）列表：全局设置 → 密钥与环境变量里列全局的（`ChatSecretsGroup`），项目设置 → 密钥里列本项目的（`ChatSecretsCard`）。
 * 行 = id（等宽）+ 种类标签 · 长度、更新时间 · 删除（先确认）。值从不返回，也不能在这里新建：
 * 密钥在输入框粘贴时起名保存，之后在 `@` 菜单的 Secrets 里引用。
 */
import { useQueryClient } from "@tanstack/react-query";
import type { ReactNode } from "react";
import { useTranslation } from "react-i18next";
import {
	type ChatSecret,
	chatSecretKeys,
	deleteChatSecret,
	useChatSecrets,
} from "../../api/chat-secret-queries";
import { EmptyPanel } from "../../components/settings/agent-config-ui";
import { UnreadableNote } from "../../components/settings/UnreadableNote";
import { useAsync } from "../../components/settings/useAsync";
import { Badge, Card, ListRow } from "../../components/ui/data";
import {
	EmptyState,
	ErrorText,
	IconButton,
} from "../../components/ui/primitives";
import { LoadError, Skeleton } from "../../components/ui/QueryState";
import { Group, GroupList, GroupRow } from "../../components/ui/workbench";
import { confirmAction } from "../../lib/confirm";
import { formatRelative } from "../../lib/format";

/** 作用域内的密钥与删除动作；全局页只列 `global`，项目页只列该项目的 `project`。 */
function useScopedChatSecrets(projectId?: string) {
	const { t } = useTranslation();
	const qc = useQueryClient();
	const query = useChatSecrets(projectId);
	const del = useAsync();
	const secrets = query.data?.secrets.filter((s) =>
		projectId
			? s.scope === "project" && s.projectId === projectId
			: s.scope === "global",
	);
	const remove = async (s: ChatSecret) => {
		const ok = await confirmAction({
			title: t("chatSecrets.deleteConfirm", { id: s.id }),
			body: t("chatSecrets.deleteBody", { id: s.id }),
			action: t("common.delete"),
			danger: true,
		});
		if (!ok) return;
		await del.run(() => deleteChatSecret(s));
		void qc.invalidateQueries({ queryKey: chatSecretKeys.all });
	};
	return {
		query,
		secrets,
		remove,
		busy: del.busy,
		error: del.error,
	};
}

/** 一行：`group` 用在全局设置的分组面板里，`list` 用在项目设置的卡片里。 */
function ChatSecretRow({
	secret: s,
	variant,
	busy,
	onDelete,
}: {
	secret: ChatSecret;
	variant: "group" | "list";
	busy: boolean;
	onDelete: () => void;
}): ReactNode {
	const { t } = useTranslation();
	const title = (
		<>
			<span className="min-w-0 truncate font-mono text-[13px]">{s.id}</span>
			{s.label && <Badge>{s.label}</Badge>}
		</>
	);
	const meta = (
		<>
			<UnreadableNote show={s.unreadable} />
			<span>{t("chatSecrets.length", { count: s.length })}</span>
			<span>{formatRelative(s.updatedAt)}</span>
		</>
	);
	const trailing = (
		<IconButton
			icon="trash"
			box="sm"
			pending={busy}
			label={t("chatSecrets.deleteLabel", { id: s.id })}
			onClick={onDelete}
		/>
	);
	return variant === "group" ? (
		<GroupRow icon="key" title={title} meta={meta} trailing={trailing} />
	) : (
		<li data-testid="chat-secret-row" data-id={s.id}>
			<ListRow title={title} meta={meta} trailing={trailing} />
		</li>
	);
}

/** 全局设置 → 密钥与环境变量：全局作用域的对话密钥。 */
export function ChatSecretsGroup(): ReactNode {
	const { t } = useTranslation();
	const { query, secrets, remove, busy, error } = useScopedChatSecrets();
	return (
		<Group id="chat-secrets" title={t("chatSecrets.title")}>
			<p className="px-1.5 text-muted text-sm">{t("chatSecrets.intro")}</p>
			{query.isPending && <Skeleton count={2} />}
			<LoadError query={query} />
			<ErrorText error={error} />
			{secrets?.length === 0 && (
				<EmptyPanel>{t("chatSecrets.empty")}</EmptyPanel>
			)}
			{secrets && secrets.length > 0 && (
				<GroupList>
					{secrets.map((s) => (
						<ChatSecretRow
							key={s.id}
							secret={s}
							variant="group"
							busy={busy}
							onDelete={() => void remove(s)}
						/>
					))}
				</GroupList>
			)}
		</Group>
	);
}

/** 项目设置 → 密钥：本项目作用域的对话密钥。 */
export function ChatSecretsCard({
	projectId,
}: {
	projectId: string;
}): ReactNode {
	const { t } = useTranslation();
	const { query, secrets, remove, busy, error } =
		useScopedChatSecrets(projectId);
	return (
		<Card title={t("chatSecrets.title")} icon="key">
			<div data-testid="chat-secrets" className="flex flex-col gap-2">
				<p className="text-muted text-sm">{t("chatSecrets.introProject")}</p>
				{query.isPending && <Skeleton variant="rows" count={2} />}
				<LoadError query={query} />
				<ErrorText error={error} />
				{secrets && secrets.length > 0 && (
					<ul className="-mx-2 flex flex-col">
						{secrets.map((s) => (
							<ChatSecretRow
								key={s.id}
								secret={s}
								variant="list"
								busy={busy}
								onDelete={() => void remove(s)}
							/>
						))}
					</ul>
				)}
				{secrets?.length === 0 && (
					<EmptyState icon="key" title={t("chatSecrets.empty")} />
				)}
			</div>
		</Card>
	);
}
