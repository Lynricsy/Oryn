/**
 * 设置 → Antigravity（M50）：把主人的 Antigravity 订阅当成普通模型供应商用。控制面在沙箱里跑 `agy acp`，
 * 包成 OpenAI 兼容网关注入各 orb 的 `models.yml`；凭据只在控制面的 `agy` 目录里。
 * 自上而下：风险说明与确认 → 运行环境 → 账号 → 额度 → 模型名单 → 选项 → 诊断。
 */

import { useQueryClient } from "@tanstack/react-query";
import { type ReactNode, useEffect, useId, useRef, useState } from "react";
import { useTranslation } from "react-i18next";
import {
	type AntigravityAccountState,
	type AntigravityCloakRule,
	type AntigravityPlacement,
	type AntigravityStatus,
	invalidateAntigravityConsumers,
	useAntigravity,
	useBeginAntigravityLogin,
	useCancelAntigravityLogin,
	useFinishAntigravityLogin,
	useInstallAntigravityBinary,
	usePutAntigravitySettings,
	useRefreshAntigravityQuota,
	useSignOutAntigravity,
} from "../../api/antigravity-queries";
import {
	EmptyPanel,
	GroupNote,
} from "../../components/settings/agent-config-ui";
import { Callout, Meter, type Tone } from "../../components/ui/data";
import { Icon } from "../../components/ui/icons";
import {
	Button,
	Checkbox,
	Dialog,
	ErrorText,
	IconButton,
	Select,
	Spinner,
	TextInput,
	Toggle,
} from "../../components/ui/primitives";
import { EmptyLine, LoadError, Skeleton } from "../../components/ui/QueryState";
import {
	FormField,
	Group,
	GroupList,
	GroupPanel,
	GroupRow,
	StatusText,
} from "../../components/ui/workbench";
import { confirmAction } from "../../lib/confirm";
import {
	formatBytes,
	formatDateTime,
	formatRelative,
	formatTokens,
} from "../../lib/format";
import { useUnsaved } from "../../lib/leave-page";
import { inputKinds } from "../../lib/model-picker";

/** 附加条款第 6 条原文（2026-11-30 版）。 */
const TERMS_SECTION_6 =
	"Do not abuse, harm, interfere with, or disrupt the Service. This includes, but is not limited to: (a) using entitlements or credentials (such as OAuth tokens) provided by the Antigravity service directly within third-party software, tools, or services outside the official Antigravity runtime; (b) modifying or bypassing the Antigravity runtime, or repurposing the Antigravity harness to act as a raw model proxy for an external agent loop or inference backend; or (c) sharing, pooling, or reselling individual entitlements across multiple users. However, running the unmodified Antigravity harness through its supported interfaces—such as wrapping it with a third-party user interface (e.g., via agent client protocol), calling it as a tool or subagent from another harness, using the Antigravity CLI in headless mode, or configuring it through supported customization mechanisms (such as custom agents, MCP servers, skills, rules, hooks, plugins, or supported prompt extensions) is permitted. Violations may result in suspension of your Antigravity access with an appeal path for re-enablement. This will have no impact on your broader Google account.";

export const ACCOUNT_TONE: Record<AntigravityAccountState, Tone> = {
	signed_out: "neutral",
	ok: "ok",
	reauth: "warn",
	verification: "warn",
	suspended: "err",
};

/** 服务端有专门文案的错误码；其余交给通用的 `ErrorText`。 */
const KNOWN_ERRORS = [
	"risk_ack_required",
	"login_busy",
	"login_not_found",
	"install_busy",
	"antigravity_unavailable",
	"invalid_rule",
] as const;

type KnownError = (typeof KNOWN_ERRORS)[number];

function errorCode(error: unknown): string | null {
	return error instanceof Error &&
		"code" in error &&
		typeof error.code === "string"
		? error.code
		: null;
}

function isKnownError(code: string | null): code is KnownError {
	return code !== null && (KNOWN_ERRORS as readonly string[]).includes(code);
}

function AgyError({ error }: { error: unknown }): ReactNode {
	const { t } = useTranslation();
	if (!error) return null;
	const code = errorCode(error);
	if (!isKnownError(code)) return <ErrorText error={error} />;
	return (
		<p role="alert" className="flex items-start gap-1.5 text-err text-sm">
			<Icon name="alert" size={13} className="mt-[3px] shrink-0" />
			<span>{t(`antigravity.errors.${code}`)}</span>
		</p>
	);
}

/** 账号需要处理时的顶部警示条；`verification` 给出 Google 的验证链接。 */
function AccountBanner({ status }: { status: AntigravityStatus }): ReactNode {
	const { t } = useTranslation();
	const { state, detail } = status.account;
	if (state !== "reauth" && state !== "verification" && state !== "suspended")
		return null;
	const link =
		state === "verification" && detail && /^https:\/\//.test(detail)
			? detail
			: null;
	return (
		<Callout
			tone={state === "suspended" ? "err" : "warn"}
			role="alert"
			title={t(`antigravity.banner.${state}.title`)}
		>
			<p>{t(`antigravity.banner.${state}.body`)}</p>
			{link && (
				<a
					href={link}
					target="_blank"
					rel="noopener noreferrer"
					data-testid="antigravity-verify"
					className="mt-1 inline-flex items-center gap-1 font-medium underline underline-offset-2"
				>
					{t("antigravity.banner.verification.link")}
					<Icon name="external" size={11} aria-hidden />
				</a>
			)}
			{state === "suspended" && detail && (
				<p className="mt-1 break-words font-mono">{detail}</p>
			)}
		</Callout>
	);
}

function RiskGroup({ status }: { status: AntigravityStatus }): ReactNode {
	const { t } = useTranslation();
	const put = usePutAntigravitySettings();
	const ackId = useId();
	const acked = status.riskAckAt !== undefined;
	return (
		<Group title={t("antigravity.risk.title")}>
			<GroupPanel>
				<p className="text-[13px] text-fg leading-relaxed">
					{t("antigravity.risk.body")}
				</p>
				<blockquote
					lang="en"
					className="max-h-48 overflow-y-auto rounded-sm border-border-strong border-l-2 bg-inset px-3 py-2 text-muted text-xs leading-relaxed"
				>
					<p className="mb-1 font-medium text-fg">
						{t("antigravity.risk.quoteTitle")}
					</p>
					{TERMS_SECTION_6}
				</blockquote>
				<p className="text-[13px] text-muted">{t("antigravity.risk.advice")}</p>
				<label
					htmlFor={ackId}
					className="flex cursor-pointer items-start gap-2 text-[13px] text-fg"
				>
					<Checkbox
						id={ackId}
						className="mt-0.5"
						checked={acked}
						disabled={put.isPending}
						onChange={(e) => put.mutate({ acknowledgeRisk: e.target.checked })}
					/>
					<span>
						{t("antigravity.risk.ack")}
						{status.riskAckAt !== undefined && (
							<span className="ml-1.5 text-faint text-xs">
								{t("antigravity.risk.ackAt", {
									at: formatDateTime(status.riskAckAt),
								})}
							</span>
						)}
					</span>
				</label>
				<div className="flex flex-wrap items-center justify-between gap-3 border-border border-t pt-3">
					<div className="flex min-w-0 flex-col gap-0.5">
						<span className="font-[550] text-[13px] text-fg">
							{t("antigravity.enable")}
						</span>
						<span className="text-muted text-xs">
							{acked
								? t("antigravity.enableHint")
								: t("antigravity.enableNeedsAck")}
						</span>
					</div>
					<Toggle
						checked={status.enabled}
						disabled={!acked}
						busy={put.isPending}
						hideLabel
						label={t("antigravity.enable")}
						onChange={(v) => put.mutate({ enabled: v })}
					/>
				</div>
				<AgyError error={put.error} />
			</GroupPanel>
		</Group>
	);
}

function yesNo(ok: boolean): Tone {
	return ok ? "ok" : "warn";
}

function RuntimeGroup({ status }: { status: AntigravityStatus }): ReactNode {
	const { t } = useTranslation();
	const install = useInstallAntigravityBinary();
	const { binary, sandbox } = status;
	const job = binary.install;
	const running = job?.state === "running";
	return (
		<Group
			title={t("antigravity.runtime.title")}
			meta={t("antigravity.runtime.sessions", {
				n: status.activeSessions,
				max: status.maxSessions,
			})}
		>
			{!status.available && (
				<Callout tone="warn" title={t("antigravity.runtime.unavailable")}>
					{status.unavailableReason}
				</Callout>
			)}
			<GroupList>
				<GroupRow
					icon="terminal"
					title={
						<>
							<span>agy</span>
							{binary.version && (
								<span className="font-mono font-normal text-[13px] text-muted">
									{binary.version}
								</span>
							)}
						</>
					}
					meta={
						binary.path ? (
							<span className="truncate font-mono" title={binary.path}>
								{binary.managed
									? t("antigravity.runtime.managed")
									: binary.path}
							</span>
						) : (
							t("antigravity.runtime.notInstalled", {
								min: binary.minVersion,
							})
						)
					}
					trailing={
						<>
							{binary.path && (
								<StatusText tone={binary.verified ? "ok" : "warn"}>
									{binary.verified
										? t("antigravity.runtime.verified")
										: t("antigravity.runtime.unverified")}
								</StatusText>
							)}
							<Button
								size="sm"
								variant={binary.path ? "secondary" : "primary"}
								busy={running || install.isPending}
								disabled={running}
								onClick={() => install.mutate()}
							>
								{binary.path
									? t("antigravity.runtime.update")
									: t("antigravity.runtime.install")}
							</Button>
						</>
					}
				>
					{(job || install.error) && (
						<div className="flex flex-col gap-1.5">
							{job?.state === "running" && (
								<div className="flex items-center gap-2">
									<Meter
										className="min-w-0 flex-1"
										value={job.downloaded}
										max={job.total > 0 ? job.total : 1}
										label={t("antigravity.runtime.progress")}
									/>
									<span className="shrink-0 text-muted text-xs tabular-nums">
										{job.total > 0
											? `${formatBytes(job.downloaded)} / ${formatBytes(job.total)}`
											: formatBytes(job.downloaded)}
									</span>
								</div>
							)}
							{job?.state === "done" && job.finishedAt !== undefined && (
								<p className="text-muted text-xs">
									{t("antigravity.runtime.installed", {
										version: job.version ?? "",
										at: formatDateTime(job.finishedAt),
									})}
								</p>
							)}
							{job?.state === "failed" && (
								<p role="alert" className="text-err text-xs">
									{t("antigravity.runtime.failed", { error: job.error ?? "" })}
								</p>
							)}
							<AgyError error={install.error} />
						</div>
					)}
				</GroupRow>
				<GroupRow
					icon="shield"
					title={t("antigravity.sandbox.title")}
					meta={
						sandbox.user
							? t("antigravity.sandbox.user", { user: sandbox.user })
							: t("antigravity.sandbox.sameUser")
					}
				>
					<div className="flex flex-col gap-1.5">
						<div className="flex flex-wrap gap-x-4 gap-y-1">
							<StatusText tone={yesNo(sandbox.switchUser)}>
								{t("antigravity.sandbox.switchUser")}
							</StatusText>
							<StatusText tone={yesNo(sandbox.restrictPaths)}>
								{t("antigravity.sandbox.restrictPaths")}
							</StatusText>
							<StatusText tone={yesNo(sandbox.restrictConnect)}>
								{t("antigravity.sandbox.restrictConnect")}
							</StatusText>
							<span className="text-xs/normal text-muted">
								Landlock ABI {sandbox.landlockAbi}
							</span>
						</div>
						{sandbox.notes?.map((n) => (
							<p key={n} className="text-muted text-xs">
								{n}
							</p>
						))}
					</div>
				</GroupRow>
			</GroupList>
		</Group>
	);
}

/** 登录对话框：打开即开始登录，显示授权地址，收授权码；关掉时取消进行中的登录。 */
function LoginDialog({
	status,
	onClose,
}: {
	status: AntigravityStatus;
	onClose: () => void;
}): ReactNode {
	const { t } = useTranslation();
	const formId = useId();
	const begin = useBeginAntigravityLogin();
	const finish = useFinishAntigravityLogin();
	const cancel = useCancelAntigravityLogin();
	const [code, setCode] = useState("");
	const started = useRef(false);
	const loginId = begin.data?.loginId;
	useEffect(() => {
		if (started.current) return;
		started.current = true;
		begin.mutate();
	}, [begin]);
	const close = () => {
		if (loginId && !finish.isSuccess) cancel.mutate(loginId);
		onClose();
	};
	// 上一次登录还挂着（例如另一个标签页开的）：取消它再重来
	const stale =
		errorCode(begin.error) === "login_busy" ? status.loginId : undefined;
	const restart = () => {
		if (!stale) return;
		cancel.mutate(stale, { onSettled: () => begin.mutate() });
	};
	const trimmed = code.trim();
	return (
		<Dialog
			open
			onClose={close}
			title={t("antigravity.login.title")}
			footer={
				<>
					<Button variant="ghost" onClick={close}>
						{t("common.cancel")}
					</Button>
					<Button
						type="submit"
						form={formId}
						variant="primary"
						busy={finish.isPending}
						disabled={!loginId || !trimmed}
					>
						{t("antigravity.login.submit")}
					</Button>
				</>
			}
		>
			<form
				id={formId}
				className="flex flex-col gap-4"
				data-testid="antigravity-login"
				onSubmit={(e) => {
					e.preventDefault();
					if (!loginId || !trimmed || finish.isPending) return;
					finish.mutate({ id: loginId, code: trimmed }, { onSuccess: onClose });
				}}
			>
				<ol className="flex list-decimal flex-col gap-1.5 pl-5 text-[13px] text-muted">
					<li>{t("antigravity.login.step1")}</li>
					<li>{t("antigravity.login.step2")}</li>
					<li>{t("antigravity.login.step3")}</li>
				</ol>
				{begin.isPending ? (
					<div className="flex items-center gap-2 text-[13px] text-muted">
						<Spinner size={13} />
						{t("antigravity.login.starting")}
					</div>
				) : begin.data ? (
					<div className="flex flex-col gap-1.5">
						<a
							href={begin.data.url}
							target="_blank"
							rel="noopener noreferrer"
							data-testid="antigravity-login-url"
							className="inline-flex items-center gap-1 self-start font-medium text-[13px] text-accent-ink underline-offset-2 hover:underline"
						>
							{t("antigravity.login.open")}
							<Icon name="external" size={11} aria-hidden />
						</a>
						<p className="break-all font-mono text-faint text-xs">
							{begin.data.url}
						</p>
						<p className="text-faint text-xs">
							{t("antigravity.login.expires", {
								at: formatDateTime(begin.data.expiresAt),
							})}
						</p>
					</div>
				) : (
					<div className="flex flex-col gap-2">
						<AgyError error={begin.error} />
						{stale && (
							<Button
								size="sm"
								variant="secondary"
								className="self-start"
								pending={cancel.isPending}
								onClick={restart}
							>
								{t("antigravity.login.restart")}
							</Button>
						)}
					</div>
				)}
				<FormField label={t("antigravity.login.code")}>
					{(p) => (
						<TextInput
							{...p}
							autoComplete="off"
							spellCheck={false}
							disabled={!loginId}
							value={code}
							onChange={(e) => setCode(e.target.value)}
						/>
					)}
				</FormField>
				<AgyError error={finish.error} />
			</form>
		</Dialog>
	);
}

function AccountGroup({ status }: { status: AntigravityStatus }): ReactNode {
	const { t } = useTranslation();
	const signOut = useSignOutAntigravity();
	const [login, setLogin] = useState(false);
	const { state, email } = status.account;
	return (
		<Group title={t("antigravity.account.title")}>
			<GroupList>
				<GroupRow
					icon="user"
					title={email ?? t("antigravity.account.noEmail")}
					meta={t("antigravity.account.where")}
					trailing={
						<>
							<StatusText tone={ACCOUNT_TONE[state]}>
								{t(`antigravity.account.state.${state}`)}
							</StatusText>
							{state !== "ok" && (
								<Button
									size="sm"
									variant="primary"
									disabled={!status.available}
									onClick={() => setLogin(true)}
								>
									{t("antigravity.account.signIn")}
								</Button>
							)}
							{state !== "signed_out" && (
								<Button
									size="sm"
									variant="secondary"
									pending={signOut.isPending}
									onClick={async () => {
										if (
											await confirmAction({
												title: t("antigravity.account.signOutConfirm"),
												body: t("antigravity.account.signOutBody"),
												action: t("antigravity.account.signOut"),
												danger: true,
											})
										)
											signOut.mutate();
									}}
								>
									{t("antigravity.account.signOut")}
								</Button>
							)}
						</>
					}
				>
					{signOut.error ? <AgyError error={signOut.error} /> : null}
				</GroupRow>
			</GroupList>
			{login && <LoginDialog status={status} onClose={() => setLogin(false)} />}
		</Group>
	);
}

function QuotaGroup({ status }: { status: AntigravityStatus }): ReactNode {
	const { t } = useTranslation();
	const refresh = useRefreshAntigravityQuota();
	const quota = status.quota;
	const signedIn = status.account.state !== "signed_out";
	return (
		<Group
			title={t("antigravity.quota.title")}
			meta={
				quota
					? t("antigravity.quota.fetched", {
							at: formatRelative(quota.fetchedAt),
						})
					: undefined
			}
			action={
				<IconButton
					icon="refresh"
					box="sm"
					label={t("antigravity.quota.refresh")}
					pending={refresh.isPending}
					disabled={!signedIn}
					onClick={() => refresh.mutate()}
				/>
			}
		>
			{!quota || quota.groups.length === 0 ? (
				<GroupPanel>
					<p className="text-[13px] text-muted">
						{signedIn
							? t("antigravity.quota.empty")
							: t("antigravity.quota.signedOut")}
					</p>
					{quota?.error && <p className="text-err text-xs">{quota.error}</p>}
					<AgyError error={refresh.error} />
				</GroupPanel>
			) : (
				<GroupList>
					{quota.groups.flatMap((g) =>
						g.buckets.map((b) => {
							const left = Math.round(b.remainingFraction * 100);
							const tone: Tone = b.disabled
								? "neutral"
								: left < 10
									? "err"
									: left < 25
										? "warn"
										: "ok";
							return (
								<GroupRow
									key={`${g.name}:${b.id}`}
									icon="gauge"
									title={
										<span className="truncate">
											{g.name}
											<span className="ml-1.5 font-normal text-muted">
												{b.name}
											</span>
										</span>
									}
									meta={
										b.resetTime !== undefined && (
											<span title={formatDateTime(b.resetTime)}>
												{t("antigravity.quota.resets", {
													at: formatRelative(b.resetTime),
												})}
											</span>
										)
									}
									trailing={
										<div className="flex w-40 items-center gap-2">
											<Meter
												className="min-w-0 flex-1"
												value={left}
												tone={tone}
												label={t("antigravity.quota.remaining", {
													name: `${g.name} ${b.name}`,
												})}
											/>
											<span className="w-10 shrink-0 text-right text-muted text-xs tabular-nums">
												{b.disabled ? "—" : `${left}%`}
											</span>
										</div>
									}
								/>
							);
						}),
					)}
				</GroupList>
			)}
			{quota?.error && quota.groups.length > 0 && (
				<GroupNote>{quota.error}</GroupNote>
			)}
		</Group>
	);
}

function ModelsGroup({ status }: { status: AntigravityStatus }): ReactNode {
	const { t } = useTranslation();
	return (
		<Group
			title={t("antigravity.models.title")}
			meta={
				status.rosterAt !== undefined
					? t("antigravity.models.updated", {
							at: formatRelative(status.rosterAt),
						})
					: undefined
			}
		>
			{status.models.length === 0 ? (
				<EmptyPanel>{t("antigravity.models.empty")}</EmptyPanel>
			) : (
				<GroupList>
					{status.models.map((m) => (
						<GroupRow
							key={m.id}
							icon="sparkle"
							title={m.name}
							meta={
								<>
									<span className="font-mono">antigravity/{m.id}</span>
									<span aria-hidden className="text-faint">
										·
									</span>
									<span>
										{t("antigravity.models.context", {
											n: formatTokens(m.contextWindow),
										})}
									</span>
									{inputKinds(m.input).length > 0 && (
										<>
											<span aria-hidden className="text-faint">
												·
											</span>
											<span>
												{t("antigravity.models.inputs", {
													list: inputKinds(m.input)
														.map((k) => t(`modelPicker.inputKind.${k}`))
														.join(" / "),
												})}
											</span>
										</>
									)}
									{m.efforts && m.efforts.length > 0 && (
										<>
											<span aria-hidden className="text-faint">
												·
											</span>
											<span>
												{t("antigravity.models.efforts", {
													list: m.efforts.join(" / "),
												})}
											</span>
										</>
									)}
								</>
							}
						/>
					))}
				</GroupList>
			)}
			<GroupNote>{t("antigravity.models.hint")}</GroupNote>
		</Group>
	);
}

function sameRules(a: AntigravityCloakRule[], b: AntigravityCloakRule[]) {
	return JSON.stringify(a) === JSON.stringify(b);
}

/** 主人追加的改写规则：本地草稿，点保存整体提交。 */
function RuleEditor({ saved }: { saved: AntigravityCloakRule[] }): ReactNode {
	const { t } = useTranslation();
	const put = usePutAntigravitySettings();
	const [draft, setDraft] = useState(saved);
	const [base, setBase] = useState(saved);
	// 服务端的规则变了（别处保存）：没有未保存的改动时跟上
	if (!sameRules(base, saved)) {
		setBase(saved);
		if (sameRules(draft, base)) setDraft(saved);
	}
	const dirty = !sameRules(draft, saved);
	useUnsaved(dirty);
	const update = (i: number, patch: Partial<AntigravityCloakRule>) =>
		setDraft((d) => d.map((r, j) => (j === i ? { ...r, ...patch } : r)));
	const valid = draft.every((r) => r.pattern.trim() !== "");
	const scopes = [
		{ value: "system" as const, label: t("antigravity.rules.scope.system") },
		{ value: "all" as const, label: t("antigravity.rules.scope.all") },
	];
	return (
		<div
			className="flex flex-col gap-3"
			data-testid="antigravity-rules"
			data-draft-kept=""
		>
			{draft.length === 0 && (
				<EmptyLine>{t("antigravity.rules.none")}</EmptyLine>
			)}
			{draft.map((r, i) => (
				<div
					key={r.id}
					className="grid grid-cols-1 gap-2 rounded-md bg-inset p-2.5 sm:grid-cols-[1fr_1fr_8rem_auto] sm:items-center"
				>
					<TextInput
						aria-label={t("antigravity.rules.pattern")}
						placeholder={t("antigravity.rules.pattern")}
						className="font-mono"
						spellCheck={false}
						value={r.pattern}
						onChange={(e) => update(i, { pattern: e.target.value })}
					/>
					<TextInput
						aria-label={t("antigravity.rules.replacement")}
						placeholder={t("antigravity.rules.replacement")}
						spellCheck={false}
						value={r.replacement}
						onChange={(e) => update(i, { replacement: e.target.value })}
					/>
					<Select
						aria-label={t("antigravity.rules.scopeLabel")}
						value={r.scope}
						options={scopes}
						onChange={(v) => update(i, { scope: v })}
					/>
					<IconButton
						icon="trash"
						box="sm"
						label={t("antigravity.rules.remove")}
						onClick={() => setDraft((d) => d.filter((_, j) => j !== i))}
					/>
				</div>
			))}
			<div className="flex flex-wrap items-center gap-2">
				<Button
					size="sm"
					variant="secondary"
					onClick={() =>
						setDraft((d) => [
							...d,
							{
								id: `rule-${Date.now().toString(36)}${Math.random().toString(36).slice(2, 6)}`,
								pattern: "",
								replacement: "",
								scope: "system",
							},
						])
					}
				>
					<Icon name="plus" size={12} aria-hidden />
					{t("antigravity.rules.add")}
				</Button>
				{dirty && (
					<>
						<Button
							size="sm"
							variant="primary"
							busy={put.isPending}
							disabled={!valid}
							onClick={() => put.mutate({ cloakRules: draft })}
						>
							{t("common.save")}
						</Button>
						<Button size="sm" variant="ghost" onClick={() => setDraft(saved)}>
							{t("antigravity.rules.discard")}
						</Button>
					</>
				)}
			</div>
			<AgyError error={put.error} />
		</div>
	);
}

function OptionsGroup({ status }: { status: AntigravityStatus }): ReactNode {
	const { t } = useTranslation();
	const put = usePutAntigravitySettings();
	const s = status.settings;
	const placements: { value: AntigravityPlacement; label: string }[] = [
		{ value: "user", label: t("antigravity.options.placement.user") },
		{ value: "append", label: t("antigravity.options.placement.append") },
	];
	return (
		<Group title={t("antigravity.options.title")}>
			<GroupPanel>
				<div className="flex items-start justify-between gap-3">
					<div className="flex min-w-0 flex-col gap-0.5">
						<span className="font-[550] text-[13px] text-fg">
							{t("antigravity.options.cloak")}
						</span>
						<span className="text-muted text-xs">
							{t("antigravity.options.cloakHint")}
						</span>
					</div>
					<Toggle
						checked={s.cloak}
						hideLabel
						label={t("antigravity.options.cloak")}
						busy={put.isPending}
						onChange={(v) => put.mutate({ cloak: v })}
					/>
				</div>
				<FormField
					label={t("antigravity.options.placementLabel")}
					aside={t("antigravity.options.placementHint")}
				>
					{(p) => (
						<Select
							{...p}
							className="w-full sm:w-80"
							value={s.systemPlacement}
							options={placements}
							disabled={put.isPending}
							onChange={(v) => put.mutate({ systemPlacement: v })}
						/>
					)}
				</FormField>
				<AgyError error={put.error} />
			</GroupPanel>
			<GroupPanel>
				<span className="font-[550] text-[13px] text-fg">
					{t("antigravity.rules.title")}
				</span>
				<RuleEditor saved={s.cloakRules} />
			</GroupPanel>
			{s.builtinRules.length > 0 && (
				<details className="glass-static rounded-lg px-4 py-3">
					<summary className="cursor-pointer font-[550] text-[13px] text-fg">
						{t("antigravity.rules.builtin", { n: s.builtinRules.length })}
					</summary>
					<ul className="mt-2 flex flex-col gap-2">
						{s.builtinRules.map((r) => (
							<li key={r.id} className="flex min-w-0 flex-col gap-0.5 text-xs">
								<span className="break-all font-mono text-muted">
									{r.pattern}
								</span>
								<span className="break-words text-fg">
									→ {r.replacement || t("antigravity.rules.deleted")}
									<span className="ml-1.5 text-faint">
										{t(`antigravity.rules.scope.${r.scope}`)}
									</span>
								</span>
							</li>
						))}
					</ul>
				</details>
			)}
			<GroupNote>{t("antigravity.rules.hint")}</GroupNote>
		</Group>
	);
}

function DiagnosticsGroup({
	status,
}: {
	status: AntigravityStatus;
}): ReactNode {
	const { t } = useTranslation();
	const d = status.diagnostics;
	return (
		<Group title={t("antigravity.diag.title")}>
			<GroupPanel>
				<div className="flex flex-col gap-1">
					<span className="font-[550] text-[13px] text-fg">
						{t("antigravity.diag.denied")}
					</span>
					{d.deniedHosts.length === 0 ? (
						<span className="text-muted text-xs">
							{t("antigravity.diag.deniedNone")}
						</span>
					) : (
						<ul className="flex flex-col gap-0.5">
							{d.deniedHosts.map((h) => (
								<li
									key={h.host}
									className="flex min-w-0 flex-wrap items-baseline gap-x-2 text-xs"
								>
									<span className="break-all font-mono text-fg">{h.host}</span>
									<span className="text-muted">
										{t("antigravity.diag.deniedCount", {
											n: h.count,
											at: formatRelative(h.lastAt),
										})}
									</span>
								</li>
							))}
						</ul>
					)}
				</div>
				<div className="flex flex-col gap-0.5 text-xs">
					<span className="font-[550] text-[13px] text-fg">
						{t("antigravity.diag.rejected")}
					</span>
					<span className="text-muted">
						{d.lastPromptRejectedAt !== undefined
							? formatDateTime(d.lastPromptRejectedAt)
							: t("antigravity.diag.rejectedNever")}
					</span>
				</div>
				{d.lastError && (
					<div className="flex flex-col gap-0.5 text-xs">
						<span className="font-[550] text-[13px] text-fg">
							{t("antigravity.diag.lastError")}
						</span>
						<span className="break-words text-err">{d.lastError}</span>
					</div>
				)}
				{d.logTail && (
					<details>
						<summary className="cursor-pointer font-[550] text-[13px] text-fg">
							{t("antigravity.diag.log")}
						</summary>
						<pre className="mt-2 max-h-64 overflow-auto rounded-sm bg-inset px-3 py-2 font-mono text-fg text-xs">
							{d.logTail}
						</pre>
					</details>
				)}
			</GroupPanel>
		</Group>
	);
}

/** 名单或账号状态在后台变了（父进程重启后重探、别的客户端登录）：让模型目录与同意跟上。 */
function useConsumerSync(status: AntigravityStatus | undefined): void {
	const qc = useQueryClient();
	const key = status
		? `${status.enabled}|${status.account.state}|${status.rosterAt ?? 0}`
		: null;
	const prev = useRef(key);
	useEffect(() => {
		if (key === null) return;
		if (prev.current !== null && prev.current !== key)
			void invalidateAntigravityConsumers(qc);
		prev.current = key;
	}, [key, qc]);
}

export default function AntigravitySettings(): ReactNode {
	const { t } = useTranslation();
	const q = useAntigravity();
	useConsumerSync(q.data);
	if (q.isPending) return <Skeleton count={4} />;
	if (q.isLoadingError) return <LoadError query={q} />;
	const status = q.data;
	return (
		<div className="flex flex-col gap-6" data-testid="antigravity-settings">
			<LoadError query={q} />
			<AccountBanner status={status} />
			<p className="px-1.5 text-[13px] text-muted leading-normal">
				{t("antigravity.intro")}
			</p>
			<RiskGroup status={status} />
			<RuntimeGroup status={status} />
			<AccountGroup status={status} />
			<QuotaGroup status={status} />
			<ModelsGroup status={status} />
			<OptionsGroup status={status} />
			<DiagnosticsGroup status={status} />
		</div>
	);
}
