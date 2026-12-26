/**
 * 设置 → 账户与设备里的「Passkey」「密码登录」「恢复码」三组（default export，由 AccountSettings 放在头像与设备之间）。
 * 只给网页会话（含 App 会话）显示：设备令牌、恢复会话调不了这些接口。
 *
 * 新增 / 删除 Passkey、设置 / 重设 / 关闭密码登录、重新生成恢复码要求 5 分钟内验证过一次身份。验证方式按可用的来：
 * 只有 Passkey → 先弹一次确认，用户点「用 Passkey 验证」后才发起系统提示——每次系统提示之前都有一次点击、中间只隔一次请求
 * （与登录页相同），Safari 不会因缺少用户手势而拒绝；所以不做「操作失败后自动补验证再重试」。
 * 已启用密码登录 → 弹对话框收密码与验证码；同时有可用的 Passkey 时对话框里也能改用 Passkey。
 * 桌面壳与移动壳的 WebView 里没有可用的 Passkey：新增 Passkey 引导到系统浏览器（壳把 `target="_blank"` 交给系统）；
 * 已启用密码登录时其余操作照常用密码验证。用户在系统提示里取消（`NotAllowedError`）或关掉验证对话框都不算错误。
 */

import { browserSupportsWebAuthn } from "@simplewebauthn/browser";
import { useQueryClient } from "@tanstack/react-query";
import { type ReactNode, useId, useState } from "react";
import { useTranslation } from "react-i18next";
import {
	addPasskey,
	beginPasswordEnroll,
	deletePasskey,
	disablePassword,
	finishPasswordEnroll,
	regenerateRecoveryCodes,
	renamePasskey,
	usePasskeys,
	useRecoveryCodeStatus,
} from "../../api/auth-queries";
import type { Schemas } from "../../api/client";
import { useMe } from "../../api/queries";
import {
	PasswordEnrollFields,
	usePasswordEnrollForm,
} from "../../components/PasswordTotp";
import {
	RecoveryCodeList,
	SaveRecoveryCodes,
} from "../../components/RecoveryCodes";
import {
	type EnsureVerified,
	useCeremony,
	useEnsureVerified,
} from "../../components/settings/reauth";
import { Badge } from "../../components/ui/data";
import {
	Button,
	Dialog,
	ErrorText,
	Field,
	IconButton,
	TextInput,
} from "../../components/ui/primitives";
import { LoadError, Skeleton } from "../../components/ui/QueryState";
import {
	Group,
	GroupList,
	GroupRow,
	Reveal,
} from "../../components/ui/workbench";
import { confirmAction } from "../../lib/confirm";
import { useMounted } from "../../lib/dialog-draft";

type Passkey = Schemas["Passkey"];

/** 行说明里的分隔点 */
const SEP = (
	<span aria-hidden className="text-faint">
		·
	</span>
);

/** 各组共用的账户状态：可用的验证方式决定敏感操作是否可做。 */
interface Account {
	webauthn: boolean;
	passwordEnabled: boolean;
	/** 至少有一种验证方式可用（能用 Passkey，或已启用密码登录） */
	canVerify: boolean;
	ensureVerified: EnsureVerified;
}

function useFormatDay(): (ts: number) => string {
	const { i18n } = useTranslation();
	return (ts) =>
		new Intl.DateTimeFormat(i18n.language, { dateStyle: "medium" }).format(ts);
}

/** 改名对话框：不需要重新验证。 */
function RenameDialog({
	passkey,
	onClose,
}: {
	passkey: Passkey;
	onClose: () => void;
}) {
	const { t } = useTranslation();
	const qc = useQueryClient();
	const mounted = useMounted();
	const [name, setName] = useState(passkey.name);
	const op = useCeremony();
	const trimmed = name.trim();
	const submit = async () => {
		if (!trimmed || trimmed === passkey.name) return;
		if (
			(await op.run(() => renamePasskey(qc, passkey.id, trimmed))) &&
			mounted.current
		)
			onClose();
	};
	return (
		<Dialog
			open
			onClose={onClose}
			title={t("account.passkeys.renameTitle")}
			footer={
				<>
					<Button onClick={onClose}>{t("common.cancel")}</Button>
					<Button
						variant="primary"
						busy={op.busy}
						disabled={!trimmed || trimmed === passkey.name}
						onClick={() => void submit()}
					>
						{t("common.save")}
					</Button>
				</>
			}
		>
			<div className="flex flex-col gap-3">
				<Field label={t("account.passkeys.name")}>
					<TextInput
						autoFocus
						value={name}
						maxLength={80}
						onChange={(e) => setName(e.target.value)}
						onKeyDown={(e) => {
							if (e.key === "Enter") void submit();
						}}
					/>
				</Field>
				<ErrorText error={op.error} />
			</div>
		</Dialog>
	);
}

/** 添加对话框：打开之前已验证过；点「添加」触发系统的注册提示。 */
function AddDialog({ onClose }: { onClose: () => void }) {
	const { t } = useTranslation();
	const qc = useQueryClient();
	const mounted = useMounted();
	const [name, setName] = useState(() => navigator.platform || "Passkey");
	const op = useCeremony();
	const submit = async () => {
		if ((await op.run(() => addPasskey(qc, name.trim()))) && mounted.current)
			onClose();
	};
	return (
		<Dialog
			open
			onClose={onClose}
			title={t("account.passkeys.addTitle")}
			footer={
				<>
					<Button onClick={onClose}>{t("common.cancel")}</Button>
					<Button
						variant="primary"
						busy={op.busy}
						onClick={() => void submit()}
					>
						{t("account.passkeys.add")}
					</Button>
				</>
			}
		>
			<div className="flex flex-col gap-3">
				<Field label={t("account.passkeys.name")}>
					<TextInput
						value={name}
						maxLength={80}
						onChange={(e) => setName(e.target.value)}
					/>
				</Field>
				<ErrorText error={op.error} />
			</div>
		</Dialog>
	);
}

function PasskeyGroup({ account }: { account: Account }) {
	const { t } = useTranslation();
	const qc = useQueryClient();
	const day = useFormatDay();
	const list = usePasskeys();
	const op = useCeremony();
	const [adding, setAdding] = useState(false);
	const [renaming, setRenaming] = useState<Passkey | null>(null);
	const items = list.data?.items ?? [];
	const { webauthn, passwordEnabled, canVerify, ensureVerified } = account;
	// 至少留一种登录方式：没启用密码登录时最后一把不能删
	const deletable = canVerify && (items.length > 1 || passwordEnabled);

	const onAdd = () =>
		void op.run(async () => {
			if (await ensureVerified()) setAdding(true);
		});

	const onDelete = async (pk: Passkey) => {
		if (
			!(await confirmAction({
				title: t("account.passkeys.deleteConfirm", { name: pk.name }),
				body: t("account.passkeys.deleteBody"),
				action: t("common.delete"),
				danger: true,
			}))
		)
			return;
		await op.run(async () => {
			if (!(await ensureVerified())) return;
			await deletePasskey(qc, pk.id);
		});
	};

	return (
		<Group
			id="passkeys"
			title={t("account.passkeys.title")}
			action={
				webauthn && canVerify ? (
					<Button
						size="sm"
						icon="plus"
						pending={op.busy || list.isPending}
						onClick={onAdd}
					>
						{t("account.passkeys.add")}
					</Button>
				) : undefined
			}
		>
			<LoadError query={list} />
			{list.isPending ? (
				<Skeleton count={2} />
			) : (
				(list.data || !webauthn) && (
					<GroupList>
						{list.data && items.length === 0 && (
							<GroupRow
								icon="key"
								title={t("account.passkeys.empty")}
								meta={t("account.passkeys.emptyHint")}
							/>
						)}
						{items.map((pk) => (
							<GroupRow
								key={pk.id}
								icon="key"
								title={
									<>
										<span className="truncate">{pk.name}</span>
										{pk.current && (
											<Badge tone="accent">
												{t("account.passkeys.current")}
											</Badge>
										)}
									</>
								}
								meta={
									<>
										<span>
											{t("account.passkeys.created", {
												date: day(pk.createdAt),
											})}
										</span>
										{SEP}
										<span>
											{t("account.passkeys.lastUsed", {
												date: pk.lastUsedAt
													? day(pk.lastUsedAt)
													: t("account.passkeys.never"),
											})}
										</span>
										{pk.backedUp && (
											<>
												{SEP}
												<span>{t("account.passkeys.synced")}</span>
											</>
										)}
									</>
								}
								trailing={
									<Reveal>
										<IconButton
											icon="edit"
											box="sm"
											label={t("account.passkeys.rename", { name: pk.name })}
											pending={op.busy}
											onClick={() => setRenaming(pk)}
										/>
										{deletable && (
											<IconButton
												icon="trash"
												box="sm"
												label={t("account.passkeys.delete", { name: pk.name })}
												pending={op.busy}
												onClick={() => void onDelete(pk)}
											/>
										)}
									</Reveal>
								}
							/>
						))}
						{!webauthn && (
							<GroupRow
								icon="globe"
								title={t("account.passkeys.browserOnlyTitle")}
								meta={
									passwordEnabled
										? t("account.passkeys.browserOnlyAdd")
										: t("account.passkeys.browserOnly")
								}
								trailing={
									<a
										href={`${window.location.origin}/settings/account`}
										target="_blank"
										rel="noreferrer"
										className="text-xs/normal text-accent-ink underline underline-offset-3"
									>
										{t("account.passkeys.openInBrowser")}
									</a>
								}
							/>
						)}
					</GroupList>
				)
			)}
			<ErrorText error={op.error} />
			{adding && <AddDialog onClose={() => setAdding(false)} />}
			{renaming && (
				<RenameDialog passkey={renaming} onClose={() => setRenaming(null)} />
			)}
		</Group>
	);
}

/** 设置 / 重设密码登录：打开之前已验证过；扫码登记 TOTP、填两次新密码与验证码后提交。 */
function PasswordEnrollDialog({
	enrollment,
	reset,
	onClose,
}: {
	enrollment: Schemas["TotpEnrollment"];
	reset: boolean;
	onClose: () => void;
}) {
	const { t } = useTranslation();
	const qc = useQueryClient();
	const formId = useId();
	const form = usePasswordEnrollForm();
	const op = useCeremony();
	const submit = async () => {
		if (!form.valid) return;
		const done = await op.run(() =>
			finishPasswordEnroll(qc, {
				enrollmentId: enrollment.enrollmentId,
				password: form.password,
				code: form.code,
			}),
		);
		if (done) onClose();
	};
	return (
		<Dialog
			open
			onClose={onClose}
			title={
				reset
					? t("account.password.resetTitle")
					: t("account.password.setupTitle")
			}
			footer={
				<>
					<Button onClick={onClose}>{t("common.cancel")}</Button>
					<Button
						type="submit"
						form={formId}
						variant="primary"
						busy={op.busy}
						disabled={!form.valid}
					>
						{t("account.password.finish")}
					</Button>
				</>
			}
		>
			<form
				id={formId}
				className="flex flex-col gap-3"
				onSubmit={(e) => {
					e.preventDefault();
					void submit();
				}}
			>
				<PasswordEnrollFields enrollment={enrollment} form={form} />
				<ErrorText error={op.error} />
			</form>
		</Dialog>
	);
}

function PasswordGroup({ account }: { account: Account }) {
	const { t } = useTranslation();
	const qc = useQueryClient();
	const op = useCeremony();
	const [enrollment, setEnrollment] = useState<
		Schemas["TotpEnrollment"] | null
	>(null);
	const { passwordEnabled: enabled, canVerify, ensureVerified } = account;

	const onEnroll = () =>
		void op.run(async () => {
			if (!(await ensureVerified())) return;
			setEnrollment(await beginPasswordEnroll());
		});

	const onDisable = async () => {
		if (
			!(await confirmAction({
				title: t("account.password.disableConfirm"),
				body: t("account.password.disableBody"),
				action: t("account.password.disable"),
				danger: true,
			}))
		)
			return;
		await op.run(async () => {
			if (!(await ensureVerified())) return;
			await disablePassword(qc);
		});
	};

	return (
		<Group id="password-login" title={t("account.password.title")}>
			<GroupList>
				<GroupRow
					icon="lock"
					title={t("account.password.rowTitle")}
					meta={
						enabled
							? t("account.password.enabled")
							: t("account.password.disabled")
					}
					trailing={
						!canVerify ? undefined : enabled ? (
							<div className="flex gap-2">
								<Button size="sm" pending={op.busy} onClick={onEnroll}>
									{t("account.password.reset")}
								</Button>
								<Button
									size="sm"
									pending={op.busy}
									onClick={() => void onDisable()}
								>
									{t("account.password.disable")}
								</Button>
							</div>
						) : (
							<Button size="sm" pending={op.busy} onClick={onEnroll}>
								{t("account.password.setup")}
							</Button>
						)
					}
				/>
			</GroupList>
			<ErrorText error={op.error} />
			{enrollment && (
				<PasswordEnrollDialog
					enrollment={enrollment}
					reset={enabled}
					onClose={() => setEnrollment(null)}
				/>
			)}
		</Group>
	);
}

/** 新生成的恢复码：只在这里展示一次，关闭后不再能看到。 */
function CodesDialog({
	codes,
	onClose,
}: {
	codes: string[];
	onClose: () => void;
}) {
	const { t } = useTranslation();
	// 按 Esc、点遮罩与右上角关闭时先问：关掉就再也看不到
	const dismiss = async () => {
		if (
			await confirmAction({
				title: t("account.recovery.leaveTitle"),
				body: t("account.recovery.leaveBody"),
				action: t("account.recovery.saved"),
			})
		)
			onClose();
	};
	return (
		<Dialog
			open
			onClose={() => void dismiss()}
			title={t("account.recovery.codesTitle")}
			footer={
				<>
					<SaveRecoveryCodes codes={codes} />
					<Button variant="primary" onClick={onClose}>
						{t("account.recovery.saved")}
					</Button>
				</>
			}
		>
			<p className="mb-3 text-muted text-sm">
				{t("account.recovery.codesHint", { n: codes.length })}
			</p>
			<RecoveryCodeList codes={codes} />
		</Dialog>
	);
}

function RecoveryGroup({ account }: { account: Account }) {
	const { t } = useTranslation();
	const qc = useQueryClient();
	const day = useFormatDay();
	const status = useRecoveryCodeStatus();
	const op = useCeremony();
	const [codes, setCodes] = useState<string[] | null>(null);
	const s = status.data;
	const low = s !== undefined && s.remaining <= 3;

	const onRegenerate = async () => {
		if (
			!(await confirmAction({
				title: t("account.recovery.regenerateConfirm"),
				body: t("account.recovery.regenerateBody"),
				action: t("account.recovery.regenerate"),
				danger: true,
			}))
		)
			return;
		await op.run(async () => {
			if (!(await account.ensureVerified())) return;
			setCodes(await regenerateRecoveryCodes(qc));
		});
	};

	return (
		<Group id="recovery-codes" title={t("account.recovery.title")}>
			<LoadError query={status} />
			{status.isPending ? (
				<Skeleton count={1} />
			) : (
				s && (
					<GroupList>
						<GroupRow
							icon="shield"
							title={t("account.recovery.rowTitle")}
							meta={
								<>
									<span className={low ? "text-warn-ink" : undefined}>
										{t("account.recovery.remaining", {
											remaining: s.remaining,
											total: s.total,
										})}
									</span>
									{s.generatedAt ? (
										<>
											{SEP}
											<span>
												{t("account.recovery.generated", {
													date: day(s.generatedAt),
												})}
											</span>
										</>
									) : null}
									{low && (
										<>
											{SEP}
											<span className="text-warn-ink">
												{t("account.recovery.low")}
											</span>
										</>
									)}
								</>
							}
							trailing={
								account.canVerify ? (
									<Button
										size="sm"
										pending={op.busy}
										onClick={() => void onRegenerate()}
									>
										{t("account.recovery.regenerate")}
									</Button>
								) : undefined
							}
						/>
					</GroupList>
				)
			)}
			<ErrorText error={op.error} />
			{codes && <CodesDialog codes={codes} onClose={() => setCodes(null)} />}
		</Group>
	);
}

export default function PasskeySettings(): ReactNode {
	const me = useMe();
	const [webauthn] = useState(() => browserSupportsWebAuthn());
	const { ensureVerified, dialog } = useEnsureVerified(webauthn);
	if (me.data?.auth.kind !== "web") return null;
	const passwordEnabled = me.data.passwordEnabled === true;
	const account: Account = {
		webauthn,
		passwordEnabled,
		canVerify: passwordEnabled || (webauthn && me.data.passkeyCount !== 0),
		ensureVerified,
	};
	return (
		<>
			<PasskeyGroup account={account} />
			<PasswordGroup account={account} />
			<RecoveryGroup account={account} />
			{dialog}
		</>
	);
}
