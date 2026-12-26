/**
 * 管理浏览器 Profile（M36）：改名、头像色（8 色加「自动」）、绑定出口代理（直连或某个代理）、「允许 Agent 选用」开关、删除。
 * 桌面 Profile 菜单头部的「管理」与设置页每行的「管理」共用这一个弹层。
 * 保存只发改动过的字段（解除代理绑定发 `proxyId: ""`）；删除先经应用内确认，被别的 orb 独占持有时禁用并说明，列表过期撞上 409 时显示持有方。
 */
import { type ReactNode, useId, useState } from "react";
import { useTranslation } from "react-i18next";
import type { Schemas } from "../../api/client";
import {
	useBrowserProxies,
	useDeleteBrowserProfile,
	useUpdateBrowserProfile,
} from "../../api/queries";
import { confirmAction } from "../../lib/confirm";
import { useSettle } from "../../lib/dialog-draft";
import {
	Button,
	Dialog,
	ErrorText,
	Select,
	type SelectOption,
	TextInput,
	Toggle,
} from "../ui/primitives";
import { LoadError } from "../ui/QueryState";
import { FormField } from "../ui/workbench";
import {
	ProfileAvatar,
	type ProfileAvatarColor,
	ProfileColorPicker,
} from "./ProfileAvatar";
import { validProfileName } from "./ProfileCreateDialog";
import { holderTitle, profileConflictOf } from "./profile-status";

type Profile = Schemas["BrowserProfile"];

export function ProfileManageDialog({
	profile,
	onClose,
}: {
	profile: Profile;
	onClose: () => void;
}): ReactNode {
	const { t } = useTranslation();
	const formId = useId();
	const update = useUpdateBrowserProfile();
	const del = useDeleteBrowserProfile();
	const proxies = useBrowserProxies();
	const [name, setName] = useState(profile.name);
	const [color, setColor] = useState<ProfileAvatarColor | "">(
		profile.avatarColor ?? "",
	);
	const [proxyId, setProxyId] = useState(profile.proxyId ?? "");
	const [agent, setAgent] = useState(profile.agentSelectable);
	// 「直连」+ 各代理；列表还没到时先放上当前绑定，下拉不至于显示成空
	const proxyOptions: SelectOption<string>[] = [
		{ value: "", label: t("browserProfiles.proxyNone") },
		...(proxies.data?.proxies ?? []).map((p) => ({
			value: p.id,
			label: p.name,
		})),
	];
	if (profile.proxyId && !proxyOptions.some((o) => o.value === profile.proxyId))
		proxyOptions.push({
			value: profile.proxyId,
			label: profile.proxyName ?? profile.proxyId,
		});
	const valid = validProfileName(name);
	const busy = update.isPending || del.isPending;
	const held = profile.holder;
	// 列表过期（持有者是刚出现的）时删除回 409：给出持有方
	const heldNow = profileConflictOf(del.error)?.holder;
	const draft = { name, color, agent, proxyId };
	const settle = useSettle(draft, onClose);

	const submit = () => {
		if (!valid || busy) return;
		const patch: Schemas["BrowserProfilePatch"] = {};
		const next = name.trim();
		if (next !== profile.name) patch.name = next;
		if (color !== (profile.avatarColor ?? "")) patch.avatarColor = color;
		if (agent !== profile.agentSelectable) patch.agentSelectable = agent;
		if (proxyId !== (profile.proxyId ?? "")) patch.proxyId = proxyId;
		if (Object.keys(patch).length === 0) {
			onClose();
			return;
		}
		update.mutate(
			{ id: profile.id, patch },
			{ onSuccess: () => settle(draft) },
		);
	};

	const remove = async () => {
		if (
			!(await confirmAction({
				title: t("browserProfiles.deleteConfirm", { name: profile.name }),
				body: t("browserProfiles.deleteConfirmBody"),
				action: t("common.delete"),
				danger: true,
			}))
		)
			return;
		del.mutate(profile.id, { onSuccess: onClose });
	};

	return (
		<Dialog
			open
			onClose={onClose}
			title={t("browserProfiles.manageTitle")}
			footer={
				<>
					<Button
						variant="danger"
						icon="trash"
						className="mr-auto"
						pending={busy}
						disabled={!!held}
						disabledReason={t("browserProfiles.deleteHeld")}
						onClick={() => void remove()}
					>
						{t("common.delete")}
					</Button>
					<Button variant="ghost" onClick={onClose}>
						{t("common.cancel")}
					</Button>
					<Button
						type="submit"
						form={formId}
						variant="primary"
						busy={update.isPending}
						disabled={!valid || busy}
					>
						{t("common.save")}
					</Button>
				</>
			}
		>
			<form
				id={formId}
				data-testid="profile-manage"
				className="flex flex-col gap-4"
				onSubmit={(e) => {
					e.preventDefault();
					submit();
				}}
			>
				<FormField label={t("browserProfiles.name")}>
					{(p) => (
						<div className="flex items-center gap-3">
							<ProfileAvatar
								profile={{
									id: profile.id,
									name: name || profile.name,
									...(color ? { avatarColor: color } : {}),
								}}
								size={34}
							/>
							<TextInput
								{...p}
								maxLength={40}
								value={name}
								onChange={(e) => setName(e.target.value)}
							/>
						</div>
					)}
				</FormField>
				<ProfileColorPicker
					value={color}
					onChange={setColor}
					autoOf={profile.id}
				/>
				<FormField
					label={t("browserProfiles.proxyBinding")}
					aside={t("browserProfiles.proxyBindingHint")}
				>
					{(p) => (
						<Select
							{...p}
							value={proxyId}
							options={proxyOptions}
							onChange={setProxyId}
						/>
					)}
				</FormField>
				<LoadError query={proxies} />
				<div className="flex flex-col gap-1.5 rounded-[14px] bg-inset px-3.5 py-3">
					<Toggle
						checked={agent}
						onChange={setAgent}
						label={t("browserProfiles.agentSelectable")}
					/>
					<p className="text-faint text-xs leading-normal">
						{t("browserProfiles.agentSelectableHint")}
					</p>
				</div>
				{held && (
					<p className="text-muted text-xs">
						{t("browserProfiles.deleteHeldBy", {
							thread: holderTitle(held, t),
						})}
					</p>
				)}
				{heldNow ? (
					<p role="alert" className="text-err text-sm">
						{t("browserProfiles.deleteHeldBy", {
							thread: holderTitle(heldNow, t),
						})}
					</p>
				) : (
					<ErrorText error={del.error} />
				)}
				<ErrorText error={update.error} />
			</form>
		</Dialog>
	);
}
