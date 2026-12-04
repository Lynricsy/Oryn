/**
 * 新建浏览器 Profile 的对话框（M36 从设置页抽出，设置页与桌面 Profile 菜单共用）：名字 + 头像色（缺省自动）。
 * 成功后关闭并回调 `onCreated`（菜单里据此对本 orb 发起切换）。
 */
import { type ReactNode, useId, useState } from "react";
import { useTranslation } from "react-i18next";
import type { Schemas } from "../../api/client";
import { useCreateBrowserProfile } from "../../api/queries";
import {
	Button,
	Dialog,
	ErrorText,
	Spinner,
	TextInput,
} from "../ui/primitives";
import { FormField } from "../ui/workbench";
import {
	ProfileAvatar,
	type ProfileAvatarColor,
	ProfileColorPicker,
} from "./ProfileAvatar";

type Profile = Schemas["BrowserProfile"];

/** 名字：trim 后 1–40 个字符、不含控制字符（服务端同样校验；出口代理的名字同一规则）。 */
export function validProfileName(name: string): boolean {
	const chars = [...name.trim()];
	return (
		chars.length >= 1 &&
		chars.length <= 40 &&
		!chars.some((c) => {
			const cp = c.codePointAt(0) ?? 0;
			return cp < 0x20 || cp === 0x7f;
		})
	);
}

export function ProfileCreateDialog({
	onClose,
	onCreated,
}: {
	onClose: () => void;
	onCreated?: (profile: Profile) => void;
}): ReactNode {
	const { t } = useTranslation();
	const formId = useId();
	const create = useCreateBrowserProfile();
	const [name, setName] = useState("");
	const [color, setColor] = useState<ProfileAvatarColor | "">("");
	const valid = validProfileName(name);
	const submit = () => {
		if (!valid || create.isPending) return;
		create.mutate(
			{ name: name.trim(), ...(color ? { avatarColor: color } : {}) },
			{
				onSuccess: (p) => {
					onClose();
					onCreated?.(p);
				},
			},
		);
	};
	return (
		<Dialog
			open
			onClose={onClose}
			title={t("browserProfiles.new")}
			footer={
				<>
					<Button variant="ghost" onClick={onClose}>
						{t("common.cancel")}
					</Button>
					<Button
						type="submit"
						form={formId}
						variant="primary"
						disabled={!valid || create.isPending}
					>
						{create.isPending && <Spinner size={13} />}
						{t("common.create")}
					</Button>
				</>
			}
		>
			<form
				id={formId}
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
									id: "",
									name: name || "?",
									...(color ? { avatarColor: color } : {}),
								}}
								size={34}
							/>
							<TextInput
								{...p}
								autoFocus
								maxLength={40}
								placeholder={t("browserProfiles.namePlaceholder")}
								value={name}
								onChange={(e) => setName(e.target.value)}
							/>
						</div>
					)}
				</FormField>
				<ProfileColorPicker value={color} onChange={setColor} />
				<ErrorText error={create.error} />
			</form>
		</Dialog>
	);
}
