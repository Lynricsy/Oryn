/**
 * 新建 / 编辑 SSH 主机。项目卡片里打开时固定 `projectId`（作用域建后不可改）。
 * 跳板候选按服务端规则：全局主机只能经全局主机，项目主机可经全局或同项目的主机；排除自己。
 * 服务端 400 / 409 的文案原样显示在表单底部。编辑时密码留空 = 沿用原密码。
 */
import { type ReactNode, useState } from "react";
import { useTranslation } from "react-i18next";
import {
	type SshHost,
	type SshHostCreate,
	useCreateSshHost,
	useSshKeys,
	useUpdateSshHost,
} from "../../../../api/ssh-queries";
import {
	Button,
	Dialog,
	ErrorText,
	Field,
	Select,
	TextInput,
	Toggle,
} from "../../../../components/ui/primitives";
import { LoadError } from "../../../../components/ui/QueryState";
import { useDialogDraft } from "../../../../lib/dialog-draft";
import { changedOnly } from "../../../../lib/patch";
import { KeyDialog } from "./KeysCard";

type Compat = "default" | "on" | "off";

export function HostDialog({
	host,
	projectId,
	hosts,
	onClose,
	onSaved,
}: {
	/** 缺省 = 新建 */
	host?: SshHost;
	/** 新建时的作用域；编辑时取 `host.projectId` */
	projectId?: string;
	/** 全部主机（选跳板用） */
	hosts: SshHost[];
	onClose: () => void;
	onSaved: (host: SshHost, created: boolean) => void;
}): ReactNode {
	const { t } = useTranslation();
	const keys = useSshKeys();
	const create = useCreateSshHost();
	const update = useUpdateSshHost();
	const scope = host ? host.projectId : projectId;
	const [name, setName] = useState(host?.name ?? "");
	const [address, setAddress] = useState(host?.address ?? "");
	const [port, setPort] = useState(String(host?.port ?? 22));
	const [username, setUsername] = useState(host?.username ?? "");
	const [authType, setAuthType] = useState(host?.authType ?? "key");
	const [keyId, setKeyId] = useState(host?.keyId ?? "");
	const [password, setPassword] = useState("");
	const [jumpHostId, setJumpHostId] = useState(host?.jumpHostId ?? "");
	const [description, setDescription] = useState(host?.description ?? "");
	const [tags, setTags] = useState(host?.tags.join(", ") ?? "");
	const [enabled, setEnabled] = useState(host?.enabled ?? true);
	const [allowAutomation, setAllowAutomation] = useState(
		host?.allowAutomation ?? false,
	);
	const [allowForward, setAllowForward] = useState(host?.allowForward ?? false);
	const [compat, setCompat] = useState<Compat>(
		host?.compat === undefined ? "default" : host.compat ? "on" : "off",
	);
	const draft = {
		name,
		address,
		port,
		username,
		authType,
		keyId,
		password,
		jumpHostId,
		description,
		tags,
		enabled,
		allowAutomation,
		allowForward,
		compat,
	};
	const [blank] = useState(draft);
	const { dirty, leave } = useDialogDraft(draft, blank, onClose);
	const [newKey, setNewKey] = useState(false);
	const pending = create.isPending || update.isPending;
	const error = create.error ?? update.error;
	const jumps = hosts.filter(
		(h) =>
			h.id !== host?.id &&
			(h.projectId === undefined || (scope && h.projectId === scope)),
	);
	const keyList = keys.data?.keys ?? [];

	const fields = () => {
		const tagList = tags
			.split(/[,，]/)
			.map((s) => s.trim())
			.filter(Boolean);
		return {
			name: name.trim(),
			address: address.trim(),
			port: Number(port) || 22,
			username: username.trim(),
			authType,
			...(authType === "key" && keyId ? { keyId } : {}),
			...(authType === "password" && password ? { password } : {}),
			description: description.trim(),
			tags: tagList,
			enabled,
			allowAutomation,
			allowForward,
		};
	};
	const patchFields = () => ({
		...fields(),
		jumpHostId: jumpHostId || null,
		compat: compat === "default" ? null : compat === "on",
	});
	// 打开时的值：编辑只交改过的字段，别处刚改的不跟着旧值写回去
	const [opened] = useState(patchFields);
	const submit = () => {
		if (host) {
			update.mutate(
				{ id: host.id, patch: changedOnly(patchFields(), opened) },
				{ onSuccess: (h) => onSaved(h, false) },
			);
			return;
		}
		const body: SshHostCreate = {
			...fields(),
			...(scope ? { projectId: scope } : {}),
			...(jumpHostId ? { jumpHostId } : {}),
			...(compat === "default" ? {} : { compat: compat === "on" }),
		};
		create.mutate(body, { onSuccess: (h) => onSaved(h, true) });
	};

	return (
		<Dialog
			open
			wide
			unsaved={dirty || pending}
			onClose={leave}
			title={
				host
					? t("sshPage.hostDialog.editTitle", { name: host.name })
					: t("sshPage.hostDialog.createTitle")
			}
			footer={
				<>
					<Button variant="ghost" onClick={leave}>
						{t("common.cancel")}
					</Button>
					<Button
						variant="primary"
						type="submit"
						form="ssh-host-form"
						busy={pending}
					>
						{host ? t("common.save") : t("sshPage.hostDialog.create")}
					</Button>
				</>
			}
		>
			<form
				id="ssh-host-form"
				className="grid gap-3 sm:grid-cols-2"
				onSubmit={(e) => {
					e.preventDefault();
					submit();
				}}
			>
				<Field
					label={t("sshPage.hostDialog.name")}
					hint={t("sshPage.hostDialog.nameHint")}
				>
					<TextInput
						value={name}
						onChange={(e) => setName(e.target.value)}
						spellCheck={false}
						autoFocus
					/>
				</Field>
				<Field label={t("sshPage.hostDialog.username")}>
					<TextInput
						value={username}
						onChange={(e) => setUsername(e.target.value)}
						spellCheck={false}
						autoComplete="off"
					/>
				</Field>
				<Field label={t("sshPage.hostDialog.address")}>
					<TextInput
						value={address}
						onChange={(e) => setAddress(e.target.value)}
						spellCheck={false}
						placeholder="10.0.0.12"
					/>
				</Field>
				<Field label={t("sshPage.hostDialog.port")}>
					<TextInput
						type="number"
						min={1}
						max={65535}
						value={port}
						onChange={(e) => setPort(e.target.value)}
					/>
				</Field>
				<Field label={t("sshPage.hostDialog.authType")}>
					<Select<"key" | "password">
						value={authType}
						onChange={setAuthType}
						options={[
							{ value: "key", label: t("sshPage.hostDialog.authKey") },
							{
								value: "password",
								label: t("sshPage.hostDialog.authPassword"),
							},
						]}
					/>
				</Field>
				{authType === "key" ? (
					// 「新建钥匙」放在 label 外：label 只关联下拉框
					<div className="flex items-end gap-2">
						<div className="min-w-0 flex-1">
							<Field label={t("sshPage.hostDialog.key")}>
								<Select
									value={keyId}
									onChange={setKeyId}
									placeholder={t("sshPage.hostDialog.pickKey")}
									options={keyList.map((k) => ({ value: k.id, label: k.name }))}
								/>
							</Field>
						</div>
						<Button icon="plus" onClick={() => setNewKey(true)}>
							{t("sshPage.hostDialog.newKey")}
						</Button>
					</div>
				) : (
					<Field label={t("sshPage.hostDialog.password")}>
						<TextInput
							type="password"
							autoComplete="new-password"
							value={password}
							onChange={(e) => setPassword(e.target.value)}
							placeholder={
								host?.hasPassword
									? t("sshPage.hostDialog.passwordKeep")
									: undefined
							}
						/>
					</Field>
				)}
				{authType === "key" && keys.error && (
					<div className="sm:col-span-2">
						<LoadError query={keys} />
					</div>
				)}
				<Field
					label={t("sshPage.hostDialog.jump")}
					hint={t("sshPage.hostDialog.jumpHint")}
				>
					<Select
						value={jumpHostId}
						onChange={setJumpHostId}
						options={[
							{ value: "", label: t("common.none") },
							...jumps.map((h) => ({
								value: h.id,
								label: h.enabled
									? h.name
									: `${h.name} (${t("sshPage.row.disabled")})`,
							})),
						]}
					/>
				</Field>
				<Field
					label={t("sshPage.hostDialog.compat")}
					hint={t("sshPage.hostDialog.compatHint")}
				>
					<Select<Compat>
						value={compat}
						onChange={setCompat}
						options={[
							{
								value: "default",
								label: t("sshPage.hostDialog.compatDefault"),
							},
							{ value: "on", label: t("sshPage.hostDialog.compatOn") },
							{ value: "off", label: t("sshPage.hostDialog.compatOff") },
						]}
					/>
				</Field>
				<div className="sm:col-span-2">
					<Field label={t("sshPage.hostDialog.description")}>
						<TextInput
							value={description}
							onChange={(e) => setDescription(e.target.value)}
							maxLength={500}
						/>
					</Field>
				</div>
				<div className="sm:col-span-2">
					<Field
						label={t("sshPage.hostDialog.tags")}
						hint={t("sshPage.hostDialog.tagsHint")}
					>
						<TextInput
							value={tags}
							onChange={(e) => setTags(e.target.value)}
							spellCheck={false}
						/>
					</Field>
				</div>
				<div className="flex flex-col gap-2 sm:col-span-2">
					<Toggle
						checked={enabled}
						onChange={setEnabled}
						label={t("sshPage.hostDialog.enabled")}
					/>
					<Toggle
						checked={allowAutomation}
						onChange={setAllowAutomation}
						label={t("sshPage.hostDialog.allowAutomation")}
					/>
					<Toggle
						checked={allowForward}
						onChange={setAllowForward}
						label={t("sshPage.hostDialog.allowForward")}
					/>
				</div>
				<div className="sm:col-span-2">
					<ErrorText error={error} />
				</div>
			</form>
			{newKey && (
				<KeyDialog
					mode="generate"
					onClose={() => setNewKey(false)}
					onCreated={(k) => setKeyId(k.id)}
				/>
			)}
		</Dialog>
	);
}
