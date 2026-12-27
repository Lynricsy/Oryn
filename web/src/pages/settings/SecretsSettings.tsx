/**
 * 设置 → 密钥与环境变量：全局密钥的名称列表（值只写不读）。
 * 分组右上「写入」打开对话框：名称、注入方式（proxy 经控制面代理注入，不进 orb / env 作为环境变量注入 agent）、值、
 * proxy 模式下允许注入的主机。行 = 名称与方式 · 允许的主机、更新时间 · ⋯（更新值 = 同名重写；删除，先确认）。
 * 其后是对话密钥（`@s:`，见 `ChatSecretsGroup`）：与这里的环境 / 出站密钥是两套。
 * 最后列出各项目自己的密钥在哪里设。
 */
import { useMutation, useQueryClient } from "@tanstack/react-query";
import { type ReactNode, useId, useState } from "react";
import { useTranslation } from "react-i18next";
import { Link } from "react-router";
import { api, type Schemas, unwrap } from "../../api/client";
import { qk, useProjects, useSecrets } from "../../api/queries";
import {
	EmptyPanel,
	GroupNote,
} from "../../components/settings/agent-config-ui";
import { UnreadableNote } from "../../components/settings/UnreadableNote";
import { Badge, ProjectBadge } from "../../components/ui/data";
import { Icon } from "../../components/ui/icons";
import {
	Button,
	Dialog,
	ErrorText,
	IconButton,
	Menu,
	Select,
	TextInput,
} from "../../components/ui/primitives";
import { LoadError, Skeleton } from "../../components/ui/QueryState";
import {
	FormField,
	Group,
	GroupList,
	GroupRow,
} from "../../components/ui/workbench";
import { confirmAction } from "../../lib/confirm";
import { useDialogDraft } from "../../lib/dialog-draft";
import { formatRelative } from "../../lib/format";
import { ChatSecretsGroup } from "./ChatSecretsGroup";
import { LINK_BUTTON } from "./link-button";

type Secret = Schemas["SecretMeta"];
type Mode = "proxy" | "env";

/** 写入对话框；`initial` 给出时是更新已有密钥（名称只读，值重新填）。 */
function SecretDialog({
	initial,
	onClose,
}: {
	initial?: Secret;
	onClose: () => void;
}): ReactNode {
	const { t } = useTranslation();
	const qc = useQueryClient();
	const formId = useId();
	const [name, setName] = useState(initial?.name ?? "");
	const [value, setValue] = useState("");
	const [mode, setMode] = useState<Mode>(initial?.mode ?? "proxy");
	const [hosts, setHosts] = useState(initial?.hosts?.join(", ") ?? "");
	const draft = { name, value, mode, hosts };
	const [saved, setSaved] = useState(draft);
	const { dirty, leave, settle } = useDialogDraft(draft, saved, onClose);
	const save = useMutation({
		mutationFn: (body: Schemas["SecretPut"]) =>
			unwrap(
				api.PUT("/api/v1/secrets/{name}", {
					params: { path: { name: name.trim() } },
					body,
				}),
			),
		onSuccess: () => qc.invalidateQueries({ queryKey: qk.secrets }),
	});
	const envNameOk = mode !== "env" || /^[A-Z_][A-Z0-9_]*$/.test(name.trim());
	const valid = name.trim() !== "" && value !== "" && envNameOk;
	return (
		<Dialog
			open
			unsaved={dirty || save.isPending}
			onClose={leave}
			title={
				initial
					? t("secrets.updateTitle", { name: initial.name })
					: t("secrets.put")
			}
			footer={
				<>
					<Button variant="ghost" onClick={leave}>
						{t("common.cancel")}
					</Button>
					<Button
						type="submit"
						form={formId}
						variant="primary"
						busy={save.isPending}
						disabled={!valid}
					>
						{t("common.save")}
					</Button>
				</>
			}
		>
			<form
				id={formId}
				className="flex flex-col gap-4"
				onSubmit={(e) => {
					e.preventDefault();
					if (!valid || save.isPending) return;
					save.mutate(
						{
							value,
							mode,
							...(mode === "proxy" && hosts.trim()
								? {
										hosts: hosts
											.split(",")
											.map((h) => h.trim())
											.filter(Boolean),
									}
								: {}),
						},
						{
							onSuccess: () => {
								// 途中又改过的留着
								if (!settle(draft)) setSaved(draft);
							},
						},
					);
				}}
			>
				<FormField
					label={t("secrets.name")}
					aside={
						mode === "env" ? t("secrets.envNameHint") : t("secrets.nameHint")
					}
				>
					{(p) => (
						<TextInput
							{...p}
							required
							readOnly={!!initial}
							autoComplete="off"
							spellCheck={false}
							className="font-mono"
							value={name}
							onChange={(e) => setName(e.target.value)}
						/>
					)}
				</FormField>
				<FormField label={t("secrets.mode")}>
					{(p) => (
						<Select<Mode>
							{...p}
							value={mode}
							onChange={setMode}
							options={[
								{ value: "proxy", label: t("secrets.modeProxy") },
								{ value: "env", label: t("secrets.modeEnv") },
							]}
						/>
					)}
				</FormField>
				<FormField label={t("secrets.value")}>
					{(p) => (
						<TextInput
							{...p}
							required
							type="password"
							autoComplete="off"
							value={value}
							onChange={(e) => setValue(e.target.value)}
						/>
					)}
				</FormField>
				{mode === "proxy" && (
					<FormField
						label={t("secrets.hosts")}
						optional={t("secrets.optional")}
						aside={t("secrets.hostsHint")}
					>
						{(p) => (
							<TextInput
								{...p}
								spellCheck={false}
								value={hosts}
								onChange={(e) => setHosts(e.target.value)}
							/>
						)}
					</FormField>
				)}
				<ErrorText error={save.error} />
			</form>
		</Dialog>
	);
}

/** 未知原因按「签名」那条说：只讲事实，不给可能没用的办法。 */
function sentToOrbKey(why: string): "no_address" | "search" | "signed" {
	return why === "no_address" || why === "search" ? why : "signed";
}

function SecretRow({
	secret: s,
	onUpdate,
}: {
	secret: Secret;
	onUpdate: () => void;
}): ReactNode {
	const { t } = useTranslation();
	const qc = useQueryClient();
	const del = useMutation({
		mutationFn: () =>
			unwrap(
				api.DELETE("/api/v1/secrets/{name}", {
					params: { path: { name: s.name } },
				}),
			),
		onSuccess: () => qc.invalidateQueries({ queryKey: qk.secrets }),
	});
	return (
		<GroupRow
			icon="key"
			title={
				<>
					<span className="truncate font-mono text-[13px]">{s.name}</span>
					<Badge tone={s.mode === "env" ? "frost" : "neutral"}>{s.mode}</Badge>
				</>
			}
			meta={
				<>
					<UnreadableNote show={s.unreadable} />
					{s.sentToOrb && (
						<span className="inline-flex items-start gap-1 text-warn">
							<Icon name="alert" size={14} className="mt-px shrink-0" />
							{t(`secrets.sentToOrb.${sentToOrbKey(s.sentToOrb)}`)}
						</span>
					)}
					{s.hosts?.map((h) => (
						<span key={h} className="font-mono text-xs">
							{h}
						</span>
					))}
					<span>{formatRelative(s.updatedAt)}</span>
				</>
			}
			trailing={
				<Menu
					trigger={(p) => (
						<IconButton
							icon="more"
							box="sm"
							label={t("secrets.more", { name: s.name })}
							{...p}
						/>
					)}
					items={[
						{
							key: "update",
							icon: "edit",
							label: t("secrets.update"),
							onSelect: onUpdate,
						},
						{
							key: "delete",
							icon: "trash",
							label: t("common.delete"),
							danger: true,
							disabled: del.isPending,
							onSelect: async () => {
								if (
									await confirmAction({
										title: t("secrets.deleteConfirm", { name: s.name }),
										body: t("secrets.deleteConfirmBody"),
										action: t("common.delete"),
										danger: true,
									})
								)
									del.mutate();
							},
						},
					]}
				/>
			}
		>
			{del.error ? <ErrorText error={del.error} /> : undefined}
		</GroupRow>
	);
}

export default function SecretsSettings(): ReactNode {
	const { t } = useTranslation();
	const secrets = useSecrets();
	const [editing, setEditing] = useState<Secret | "new" | null>(null);
	const list = secrets.data?.secrets ?? [];
	return (
		<>
			<Group
				id="secrets"
				title={t("secrets.title")}
				tip={t("secrets.scopeTip")}
				action={
					<Button size="sm" icon="plus" onClick={() => setEditing("new")}>
						{t("secrets.add")}
					</Button>
				}
			>
				{secrets.isPending && <Skeleton />}
				<LoadError query={secrets} />
				{secrets.isSuccess && list.length === 0 && (
					<EmptyPanel>{t("secrets.empty")}</EmptyPanel>
				)}
				{list.length > 0 && (
					<GroupList>
						{list.map((s) => (
							<SecretRow
								key={s.name}
								secret={s}
								onUpdate={() => setEditing(s)}
							/>
						))}
					</GroupList>
				)}
				{editing && (
					<SecretDialog
						initial={editing === "new" ? undefined : editing}
						onClose={() => setEditing(null)}
					/>
				)}
			</Group>
			<ChatSecretsGroup />
			<ProjectSecretsGroup />
		</>
	);
}

/** 只给一个项目用的密钥在各自的项目设置里，这里列出入口。 */
function ProjectSecretsGroup(): ReactNode {
	const { t } = useTranslation();
	const query = useProjects();
	const projects = query.data?.projects;
	if (projects?.length === 0) return null;
	return (
		<Group id="project-secrets" title={t("secrets.projects")}>
			<LoadError query={query} />
			{query.isPending && <Skeleton count={2} />}
			<GroupList>
				{projects?.map((p) => (
					<GroupRow
						key={p.id}
						leading={<ProjectBadge name={p.name} icon={p.icon} size={28} />}
						title={<span className="truncate">{p.name}</span>}
						trailing={
							<Link
								to={`/projects/${p.id}/settings/secrets`}
								aria-label={t("secrets.projectOpenNamed", { name: p.name })}
								className={LINK_BUTTON}
							>
								{t("secrets.projectOpen")}
								<Icon name="chevronRight" size={13} aria-hidden />
							</Link>
						}
					/>
				))}
			</GroupList>
			<GroupNote>{t("secrets.projectsHint")}</GroupNote>
		</Group>
	);
}
