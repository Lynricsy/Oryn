/**
 * 设置 → 密码：1Password 代填登录。
 * - `op` CLI：路径、版本、来源（Oryn 安装 / PATH）；平台有固定版本安装包时可安装或更新（同步请求，装完才应答）。
 * - 账号：未连接时是连接表单；已连接时显示地址、邮箱、是否可用、登录项数与最近检查时间，可更换（同一表单）或断开。
 * Secret Key 与主密码只在提交那一刻进请求体：提交后立即清空输入框，请求结束就释放 mutation 里的变量。
 */
import { type ReactNode, useId, useState } from "react";
import { useTranslation } from "react-i18next";
import { ApiError } from "../../api/client";
import {
	type OnePasswordStatus,
	useDeleteOnePasswordAccount,
	useInstallOnePasswordCli,
	useOnePassword,
	usePutOnePasswordAccount,
} from "../../api/onepassword-queries";
import { GroupNote } from "../../components/settings/agent-config-ui";
import { Badge, Callout } from "../../components/ui/data";
import {
	Button,
	ErrorText,
	Spinner,
	TextInput,
} from "../../components/ui/primitives";
import {
	FormField,
	Group,
	GroupList,
	GroupPanel,
	GroupRow,
	StatusText,
} from "../../components/ui/workbench";
import { confirmAction } from "../../lib/confirm";
import { formatDateTime } from "../../lib/format";
import { useUnsaved } from "../../lib/leave-page";

const DEFAULT_ADDRESS = "my.1password.com";

function CliGroup({ cli }: { cli: OnePasswordStatus["cli"] }): ReactNode {
	const { t } = useTranslation();
	const install = useInstallOnePasswordCli();
	const version = cli.pinnedVersion ?? "";
	// 已是 Oryn 装的固定版本就不再提供按钮；PATH 里的 `op` 可以改用 Oryn 安装的版本
	const current = cli.managed && !!cli.version && cli.version === version;
	const label =
		cli.managed && cli.path
			? t("onePassword.cli.update", { version })
			: t("onePassword.cli.install", { version });
	return (
		<Group id="op-cli" title={t("onePassword.cli.title")}>
			<GroupList>
				<GroupRow
					icon="terminal"
					title={
						<>
							op
							{cli.version && (
								<span className="break-all font-mono font-normal text-[13px] text-muted">
									{cli.version}
								</span>
							)}
						</>
					}
					meta={
						cli.path ? (
							<>
								<span className="break-all font-mono">{cli.path}</span>
								<span>
									{cli.managed
										? t("onePassword.cli.managed")
										: t("onePassword.cli.fromPath")}
								</span>
							</>
						) : (
							t("onePassword.cli.missing")
						)
					}
					trailing={
						cli.installable &&
						!current && (
							<Button
								size="sm"
								variant={cli.path ? "secondary" : "primary"}
								disabled={install.isPending}
								onClick={() => install.mutate()}
							>
								{install.isPending && <Spinner size={12} />}
								{label}
							</Button>
						)
					}
				>
					{install.isPending ? (
						<p role="status" className="text-muted text-xs">
							{t("onePassword.cli.installing")}
						</p>
					) : (
						<ErrorText error={install.error} />
					)}
				</GroupRow>
			</GroupList>
			{!cli.path && !cli.installable && (
				<Callout tone="warn">{t("onePassword.cli.manual")}</Callout>
			)}
		</Group>
	);
}

/** 连接失败：`op` 的登录报错原样给出（控制面已去掉凭据），找不到 `op` 指向上面的安装。 */
function SignInError({ error }: { error: Error | null }): ReactNode {
	const { t } = useTranslation();
	if (!error) return null;
	if (error instanceof ApiError && error.code === "signin_failed")
		return (
			<Callout
				tone="err"
				role="alert"
				title={t("onePassword.form.signinFailed")}
			>
				<span className="break-words">{error.message}</span>
			</Callout>
		);
	if (error instanceof ApiError && error.code === "op_not_installed")
		return (
			<Callout tone="err" role="alert">
				{t("onePassword.form.opMissing")}
			</Callout>
		);
	return <ErrorText error={error} />;
}

function AccountForm({
	account,
	cliReady,
	onCancel,
	onDone,
}: {
	account?: OnePasswordStatus["account"];
	cliReady: boolean;
	onCancel?: () => void;
	onDone?: () => void;
}): ReactNode {
	const { t } = useTranslation();
	const formId = useId();
	const put = usePutOnePasswordAccount();
	const [address, setAddress] = useState(account?.address ?? DEFAULT_ADDRESS);
	const [email, setEmail] = useState(account?.email ?? "");
	const [secretKey, setSecretKey] = useState("");
	const [password, setPassword] = useState("");
	const [error, setError] = useState<Error | null>(null);
	useUnsaved(
		address !== (account?.address ?? DEFAULT_ADDRESS) ||
			email !== (account?.email ?? "") ||
			secretKey !== "" ||
			password !== "",
	);
	const body = {
		address: address.trim(),
		email: email.trim(),
		secretKey: secretKey.trim(),
		password,
	};
	const valid = !!(body.address && body.email && body.secretKey && password);
	const disabled = !cliReady || put.isPending;
	return (
		<GroupPanel>
			<form
				id={formId}
				data-draft-kept=""
				className="flex flex-col gap-4"
				onSubmit={(e) => {
					e.preventDefault();
					if (!valid || disabled) return;
					setError(null);
					setSecretKey("");
					setPassword("");
					put.mutate(body, {
						onSuccess: () => onDone?.(),
						// 失败原因留在本地状态里，清掉 mutation 里带凭据的 variables
						onSettled: (_data, err) => {
							setError(err);
							put.reset();
						},
					});
				}}
			>
				<div className="grid gap-4 sm:grid-cols-2">
					<FormField label={t("onePassword.form.address")}>
						{(p) => (
							<TextInput
								{...p}
								name="address"
								autoComplete="off"
								spellCheck={false}
								required
								disabled={disabled}
								value={address}
								onChange={(e) => setAddress(e.target.value)}
							/>
						)}
					</FormField>
					<FormField label={t("onePassword.form.email")}>
						{(p) => (
							<TextInput
								{...p}
								name="email"
								type="email"
								autoComplete="off"
								spellCheck={false}
								required
								disabled={disabled}
								value={email}
								onChange={(e) => setEmail(e.target.value)}
							/>
						)}
					</FormField>
					<FormField label={t("onePassword.form.secretKey")}>
						{(p) => (
							<TextInput
								{...p}
								name="secretKey"
								type="password"
								autoComplete="off"
								spellCheck={false}
								required
								disabled={disabled}
								placeholder="A3-"
								value={secretKey}
								onChange={(e) => setSecretKey(e.target.value)}
							/>
						)}
					</FormField>
					<FormField label={t("onePassword.form.password")}>
						{(p) => (
							<TextInput
								{...p}
								name="password"
								type="password"
								autoComplete="off"
								required
								disabled={disabled}
								value={password}
								onChange={(e) => setPassword(e.target.value)}
							/>
						)}
					</FormField>
				</div>
				{!cliReady && (
					<p className="text-muted text-xs">{t("onePassword.form.needCli")}</p>
				)}
				<SignInError error={error} />
				<div className="flex flex-wrap justify-end gap-2">
					{onCancel && (
						<Button variant="ghost" disabled={put.isPending} onClick={onCancel}>
							{t("common.cancel")}
						</Button>
					)}
					<Button
						type="submit"
						form={formId}
						variant="primary"
						disabled={!valid || disabled}
					>
						{put.isPending && <Spinner size={13} />}
						{t("onePassword.form.connect")}
					</Button>
				</div>
			</form>
		</GroupPanel>
	);
}

function AccountRows({
	account,
	onChange,
}: {
	account: NonNullable<OnePasswordStatus["account"]>;
	onChange: () => void;
}): ReactNode {
	const { t } = useTranslation();
	const del = useDeleteOnePasswordAccount();
	return (
		<>
			<GroupList>
				<GroupRow
					icon="user"
					title={<span className="break-all">{account.email}</span>}
					meta={<span className="break-all font-mono">{account.address}</span>}
					trailing={
						<StatusText
							tone={account.signedIn ? "ok" : account.error ? "err" : "neutral"}
						>
							{account.signedIn
								? t("onePassword.account.ok")
								: account.error
									? t("onePassword.account.failed")
									: t("onePassword.account.unchecked")}
						</StatusText>
					}
				>
					{account.error && (
						<p
							role="alert"
							className="whitespace-pre-wrap break-words font-mono text-err text-xs"
						>
							{account.error}
						</p>
					)}
				</GroupRow>
				<GroupRow
					icon="key"
					title={t("onePassword.account.logins")}
					meta={
						account.checkedAt &&
						t("onePassword.account.checkedAt", {
							at: formatDateTime(account.checkedAt),
						})
					}
					trailing={
						<span className="text-[12.5px] text-muted">
							{account.loginCount === undefined
								? t("onePassword.account.unknown")
								: t("onePassword.account.count", {
										count: account.loginCount,
									})}
						</span>
					}
				/>
			</GroupList>
			<ErrorText error={del.error} />
			<div className="flex flex-wrap justify-end gap-2 px-1.5">
				<Button size="sm" disabled={del.isPending} onClick={onChange}>
					{t("onePassword.account.change")}
				</Button>
				<Button
					size="sm"
					variant="danger"
					disabled={del.isPending}
					onClick={async () => {
						if (
							await confirmAction({
								title: t("onePassword.account.disconnectConfirm"),
								body: t("onePassword.account.disconnectBody"),
								action: t("onePassword.account.disconnect"),
								danger: true,
							})
						)
							del.mutate();
					}}
				>
					{del.isPending && <Spinner size={12} />}
					{t("onePassword.account.disconnect")}
				</Button>
			</div>
		</>
	);
}

export default function OnePasswordSettings(): ReactNode {
	const { t } = useTranslation();
	const { data, error } = useOnePassword();
	const [changing, setChanging] = useState(false);
	if (!data)
		return (
			<GroupPanel>
				{error ? <ErrorText error={error} /> : <Spinner />}
			</GroupPanel>
		);
	const { cli, account } = data;
	return (
		<div className="flex flex-col gap-6">
			<p className="px-1.5 text-[13px] text-muted leading-normal">
				{t("onePassword.intro")}
			</p>
			<ErrorText error={error} />
			<CliGroup cli={cli} />
			<Group
				id="op-account"
				title={t("onePassword.account.title")}
				meta={
					<Badge tone={account?.signedIn ? "ok" : "neutral"}>
						{account
							? t("onePassword.account.connected")
							: t("onePassword.account.notConnected")}
					</Badge>
				}
			>
				{account && !changing ? (
					<AccountRows account={account} onChange={() => setChanging(true)} />
				) : (
					<AccountForm
						// 更换账号时从当前地址与邮箱起填
						key={account ? "change" : "connect"}
						account={account}
						cliReady={!!cli.path}
						onCancel={account ? () => setChanging(false) : undefined}
						onDone={() => setChanging(false)}
					/>
				)}
				<GroupNote>{t("onePassword.note")}</GroupNote>
			</Group>
			<Callout tone="warn" title={t("onePassword.risk.title")}>
				{t("onePassword.risk.body")}
			</Callout>
		</div>
	);
}
