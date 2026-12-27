import type { UseMutationResult } from "@tanstack/react-query";
import { type ReactNode, useEffect, useId, useState } from "react";
import { useTranslation } from "react-i18next";
import type { Schemas } from "../../api/client";
import {
	useAlipayWallet,
	useBeginLinkLogin,
	useCancelLinkLogin,
	useInstallAlipayCli,
	useInstallLinkCli,
	usePayments,
	usePutPaymentsSettings,
	useSignOutLink,
} from "../../api/payments-queries";
import { Markdown } from "../../components/markdown/Markdown";
import { GroupNote } from "../../components/settings/agent-config-ui";
import { Badge, Callout } from "../../components/ui/data";
import { InfoTip } from "../../components/ui/InfoTip";
import {
	Button,
	Dialog,
	ErrorText,
	Spinner,
	TextInput,
	Toggle,
} from "../../components/ui/primitives";
import { QrCode } from "../../components/ui/QrCode";
import { LoadError, Skeleton } from "../../components/ui/QueryState";
import {
	FormField,
	Group,
	GroupList,
	GroupPanel,
	GroupRow,
	StatusText,
} from "../../components/ui/workbench";
import { confirmAction } from "../../lib/confirm";
import { showToast } from "../../state/toasts";

/** 开关表示主人的选择；徽标表示当前是否真的能用，例如 Link 还需要登录。 */
function PaymentGroup({
	provider,
	status,
	install,
	children,
}: {
	provider: "alipay" | "link";
	status: Schemas["PaymentsStatus"];
	install: UseMutationResult<Schemas["PaymentsStatus"], Error, void>;
	children: ReactNode;
}): ReactNode {
	const { t } = useTranslation();
	const put = usePutPaymentsSettings();
	const { enabled, active, binary } = status[provider];
	const { serverName, conflict } = status.link;
	const configured = !binary.managed && !!binary.path;
	const job = binary.install;
	const busy = job?.state === "running" || install.isPending;
	return (
		<Group
			id={`payment-${provider}`}
			title={t(`payments.${provider}.title`)}
			meta={
				<Badge tone={active ? "ok" : "neutral"}>
					{active
						? t("payments.active")
						: enabled
							? t("payments.unavailable")
							: t("payments.inactive")}
				</Badge>
			}
			action={
				<Toggle
					hideLabel
					label={t(`payments.${provider}.enable`)}
					checked={enabled}
					disabled={!binary.path}
					busy={put.isPending}
					onChange={(v) =>
						put.mutate(
							provider === "alipay" ? { alipayEnabled: v } : { linkEnabled: v },
						)
					}
				/>
			}
		>
			<ErrorText error={put.error} />
			<GroupList>
				<GroupRow
					icon="terminal"
					title={
						<>
							{provider === "alipay" ? "alipay-bot" : "link-cli"}
							{binary.version && (
								<span className="break-all font-mono font-normal text-[13px] text-muted">
									{binary.version}
								</span>
							)}
						</>
					}
					meta={
						<>
							{binary.path ? (
								<span className="break-all font-mono">{binary.path}</span>
							) : (
								t("payments.notInstalled")
							)}
							{configured &&
								t("payments.configured", {
									key:
										provider === "alipay" ? "alipay.bot_path" : "link.cli_path",
								})}
						</>
					}
					trailing={
						!configured && (
							<Button
								size="sm"
								variant={binary.path ? "secondary" : "primary"}
								busy={busy}
								disabled={!status.nodeAvailable}
								onClick={() => install.mutate()}
							>
								{binary.path ? t("payments.update") : t("payments.install")}
							</Button>
						)
					}
				>
					{install.error ? (
						<ErrorText error={install.error} />
					) : (
						!busy &&
						job?.state === "failed" && (
							<p
								role="alert"
								className="whitespace-pre-wrap break-words font-mono text-err text-xs"
							>
								{t("payments.installFailed")} {job.error}
							</p>
						)
					)}
				</GroupRow>
				{children}
			</GroupList>
			{provider === "link" && (
				<>
					{conflict && (
						<Callout tone="warn" role="alert">
							{t("payments.link.conflict", { serverName })}
						</Callout>
					)}
					<GroupNote>{t("payments.link.note")}</GroupNote>
				</>
			)}
		</Group>
	);
}

function WalletResult({
	result,
}: {
	result: Schemas["AlipayWalletResult"];
}): ReactNode {
	const { t } = useTranslation();
	const content = (
		<div className="flex min-w-0 flex-col gap-2 break-words">
			<Markdown text={result.text} />
			{result.images.map(({ mime, data }) => (
				<img
					key={data}
					src={`data:${mime};base64,${data}`}
					alt={t("payments.alipay.qr")}
					className="h-auto w-full max-w-[240px] self-start"
				/>
			))}
		</div>
	);
	return result.failed ? (
		<Callout tone="warn" role="alert" title={t("payments.alipay.failed")}>
			{content}
		</Callout>
	) : (
		<GroupPanel>{content}</GroupPanel>
	);
}

function AlipayWallet({ installed }: { installed: boolean }): ReactNode {
	const { t } = useTranslation();
	const formId = useId();
	const wallet = useAlipayWallet();
	const [code, setCode] = useState<string | null>(null);
	const [result, setResult] = useState<Schemas["AlipayWalletResult"]>();
	const disabled = !installed || wallet.isPending;
	const close = () => {
		setCode(null);
		wallet.reset();
	};
	// 单独保留回复，提交成功后立即释放包含授权码的 mutation。
	const request = (body: Schemas["AlipayWalletRequest"]) => {
		setResult(undefined);
		wallet.mutate(body, {
			onSuccess: (response) => {
				setResult(response);
				close();
			},
		});
	};
	const trimmed = code?.trim();
	return (
		<GroupRow icon="coin" title={t("payments.alipay.wallet")}>
			<div className="flex flex-col gap-2.5">
				<div className="flex flex-wrap gap-2">
					{(["status", "open", "manage"] as const).map((action) => (
						<Button
							key={action}
							size="sm"
							busy={wallet.isPending && wallet.variables.action === action}
							disabled={disabled}
							onClick={() => request({ action })}
						>
							{t(`payments.alipay.${action}`)}
						</Button>
					))}
					<Button
						size="sm"
						disabled={disabled}
						onClick={() => {
							wallet.reset();
							setCode("");
						}}
					>
						{t("payments.alipay.bind")}
					</Button>
				</div>
				{code === null && <ErrorText error={wallet.error} />}
				{result && <WalletResult result={result} />}
			</div>
			{code !== null && (
				<Dialog
					open
					title={t("payments.alipay.bindTitle")}
					onClose={wallet.isPending ? undefined : close}
					footer={
						<>
							<Button
								variant="ghost"
								disabled={wallet.isPending}
								onClick={close}
							>
								{t("common.cancel")}
							</Button>
							<Button
								variant="primary"
								type="submit"
								form={formId}
								busy={wallet.isPending}
								disabled={disabled || !trimmed}
							>
								{t("common.submit")}
							</Button>
						</>
					}
				>
					<form
						id={formId}
						className="flex flex-col gap-3"
						onSubmit={(e) => {
							e.preventDefault();
							if (!disabled && trimmed)
								request({ action: "bind", code: trimmed });
						}}
					>
						<p className="text-muted text-sm">
							{t("payments.alipay.bindHint")}
						</p>
						<FormField label={t("payments.alipay.code")}>
							{(props) => (
								<TextInput
									{...props}
									name="code"
									autoComplete="one-time-code"
									spellCheck={false}
									required
									disabled={disabled}
									value={code}
									onChange={(e) => setCode(e.target.value)}
								/>
							)}
						</FormField>
						<ErrorText error={wallet.error} />
					</form>
				</Dialog>
			)}
		</GroupRow>
	);
}

function LinkAccount({ link }: { link: Schemas["PaymentsLink"] }): ReactNode {
	const { t } = useTranslation();
	const begin = useBeginLinkLogin();
	const cancel = useCancelLinkLogin();
	const signOut = useSignOutLink();
	const { account, login } = link;
	const signedIn = account.state === "signed_in";
	const [open, setOpen] = useState(false);
	useEffect(() => {
		if (open && signedIn) {
			setOpen(false);
			showToast({ text: t("payments.link.success") });
		}
	}, [open, signedIn, t]);
	// 如果还在申请设备码，同一 mutation scope 会让取消请求排在申请之后。
	const close = () => {
		if (login?.state === "pending" || begin.isPending) cancel.mutate();
		setOpen(false);
	};
	const pending =
		login?.state === "pending" && /^https:\/\//.test(login.verificationUrl);
	const error = signOut.error ?? cancel.error;
	return (
		<>
			<GroupRow
				icon="user"
				title={t("payments.link.account")}
				trailing={
					<>
						<StatusText tone={signedIn ? "ok" : "neutral"}>
							{t(`payments.link.${account.state}`)}
						</StatusText>
						{signedIn ? (
							<Button
								size="sm"
								pending={signOut.isPending}
								onClick={async () => {
									if (
										await confirmAction({
											title: t("payments.link.signOutConfirm"),
											body: t("payments.link.signOutBody"),
											action: t("payments.link.signOut"),
											danger: true,
										})
									)
										signOut.mutate();
								}}
							>
								{t("payments.link.signOut")}
							</Button>
						) : (
							<Button
								size="sm"
								variant="primary"
								busy={cancel.isPending || begin.isPending}
								disabled={!link.binary.path}
								onClick={() => {
									cancel.reset();
									setOpen(true);
									begin.mutate();
								}}
							>
								{t("payments.link.signIn")}
							</Button>
						)}
					</>
				}
			>
				{account.error ? (
					<p role="alert" className="break-words text-err text-xs">
						{account.error}
					</p>
				) : (
					error && <ErrorText error={error} />
				)}
			</GroupRow>
			{open && !signedIn && (
				<Dialog
					open
					title={t("payments.link.loginTitle")}
					onClose={close}
					footer={
						<Button variant="ghost" onClick={close}>
							{t("common.cancel")}
						</Button>
					}
				>
					{begin.isPending ? (
						<Spinner />
					) : pending && !begin.error ? (
						<div className="flex flex-col items-center gap-4 py-2 text-center text-sm">
							<p className="text-muted">{t("payments.link.loginHint")}</p>
							<p className="max-w-full select-all break-words font-mono font-semibold text-fg text-lg">
								{login.phrase}
							</p>
							<QrCode
								text={login.verificationUrl}
								label={t("payments.link.qr")}
							/>
							<a
								href={login.verificationUrl}
								target="_blank"
								rel="noopener noreferrer"
								className="max-w-full break-all text-accent-ink underline underline-offset-2"
							>
								{login.verificationUrl}
							</a>
						</div>
					) : (
						<div className="flex flex-col items-start gap-3">
							{begin.error ? (
								<ErrorText error={begin.error} />
							) : (
								<Callout
									tone="warn"
									role="alert"
									title={
										login?.state === "expired"
											? t("payments.link.expired")
											: t("payments.link.failed")
									}
								>
									{login?.error}
								</Callout>
							)}
							<Button onClick={() => begin.mutate()}>
								{t("payments.retry")}
							</Button>
						</div>
					)}
				</Dialog>
			)}
		</>
	);
}

export default function PaymentsSettings(): ReactNode {
	const { t } = useTranslation();
	const q = usePayments();
	const { data } = q;
	const installAlipay = useInstallAlipayCli();
	const installLink = useInstallLinkCli();
	if (!data) return q.error ? <LoadError query={q} /> : <Skeleton count={4} />;
	const { server } = data.link;
	return (
		<div className="flex flex-col gap-6">
			<div className="flex items-start gap-1.5 px-1.5 text-[13px] text-muted leading-normal">
				<p className="min-w-0">{t("payments.intro")}</p>
				<span className="mt-px inline-flex">
					<InfoTip label={t("ui.tipOf", { name: t("settings.payments") })}>
						{t("payments.introTip")}
					</InfoTip>
				</span>
			</div>
			<LoadError query={q} />
			{!data.nodeAvailable && (
				<Callout tone="warn">{t("payments.noNode")}</Callout>
			)}
			<PaymentGroup provider="alipay" status={data} install={installAlipay}>
				<AlipayWallet installed={!!data.alipay.binary.path} />
			</PaymentGroup>
			<PaymentGroup provider="link" status={data} install={installLink}>
				<LinkAccount link={data.link} />
				<GroupRow
					icon="plugs"
					title={t("payments.link.server")}
					meta={
						server.url && (
							<span className="break-all font-mono">{server.url}</span>
						)
					}
					trailing={
						<>
							{server.state === "starting" && <Spinner size={12} />}
							<StatusText
								tone={
									server.state === "running"
										? "ok"
										: server.state === "failed"
											? "err"
											: "neutral"
								}
							>
								{t(`payments.link.state.${server.state}`)}
							</StatusText>
						</>
					}
				>
					{server.state === "failed" && server.error && (
						<p
							role="alert"
							className="whitespace-pre-wrap break-words font-mono text-err text-xs"
						>
							{server.error}
						</p>
					)}
				</GroupRow>
			</PaymentGroup>
		</div>
	);
}
