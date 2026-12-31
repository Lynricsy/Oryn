/** 设置 → 供应商登录。切换只把供应商 id 放进地址，Antigravity 沿用独立的风险确认、安装与诊断流程。 */

import { lazy, type ReactNode, Suspense } from "react";
import { useTranslation } from "react-i18next";
import { Link, useNavigate, useSearchParams } from "react-router";
import type { Schemas } from "../../api/client";
import {
	useDeleteProviderAccount,
	useProviderLogins,
	useRefreshProviderLogins,
} from "../../api/provider-login-queries";
import { CopyButton } from "../../components/ui/CopyButton";
import { Callout, Meter } from "../../components/ui/data";
import { Button, ErrorText, Spinner } from "../../components/ui/primitives";
import { EmptyLine, LoadError, Skeleton } from "../../components/ui/QueryState";
import {
	Group,
	GroupList,
	GroupPanel,
	GroupRow,
	StatusText,
} from "../../components/ui/workbench";
import { confirmAction } from "../../lib/confirm";
import { formatDateTime, formatTokens } from "../../lib/format";
import { hasRegisteredUnsaved, leaveThen } from "../../lib/leave-page";
import ProviderLoginActions from "./ProviderLoginActions";

const AntigravitySettings = lazy(() => import("./AntigravitySettings"));
const RelayQuotaSettings = lazy(() => import("./RelayQuotaSettings"));
const providers = [
	{ id: "stencil", name: "Stencil" },
	{ id: "openai-codex", name: "Codex" },
	{ id: "anthropic", name: "Claude Code" },
	{ id: "antigravity", name: "Antigravity" },
	/** models.yml 里自己配的供应商（反代） */
	{ id: "custom", name: "" },
] as const;
type ManagedProvider = Exclude<
	(typeof providers)[number]["id"],
	"antigravity" | "custom"
>;

function Limit({ limit }: { limit: Schemas["ProviderLoginLimit"] }): ReactNode {
	const { t, i18n } = useTranslation();
	const label = [limit.label, limit.window].filter(Boolean).join(" ");
	const fraction =
		limit.usedFraction ??
		(limit.used !== undefined && limit.limit && limit.limit > 0
			? limit.used / limit.limit
			: undefined);
	const amount = (n: number) =>
		[n.toLocaleString(i18n.language), limit.unit].filter(Boolean).join(" ");
	return (
		<div className="flex flex-col gap-1.5">
			<div className="flex flex-wrap items-center justify-between gap-1 text-fg">
				<span className="font-medium">{label}</span>
				{fraction !== undefined && (
					<span>
						{t("providerLogins.used", {
							amount: fraction.toLocaleString(i18n.language, {
								style: "percent",
								maximumFractionDigits: 1,
							}),
						})}
					</span>
				)}
			</div>
			{fraction !== undefined && (
				<Meter
					label={label}
					tone={fraction >= 1 ? "err" : fraction >= 0.9 ? "warn" : "neutral"}
					value={Math.min(100, Math.max(0, fraction * 100))}
				/>
			)}
			<div className="flex flex-wrap gap-x-3 gap-y-1 text-xs">
				{limit.status && <span>{limit.status}</span>}
				{limit.used !== undefined && (
					<span>
						{t("providerLogins.used", { amount: amount(limit.used) })}
					</span>
				)}
				{limit.limit !== undefined && (
					<span>
						{t("providerLogins.limit", { amount: amount(limit.limit) })}
					</span>
				)}
				{limit.remaining !== undefined && (
					<span>
						{t("providerLogins.remaining", { amount: amount(limit.remaining) })}
					</span>
				)}
				{limit.resetsAt !== undefined && (
					<span>
						{t("providerLogins.reset", { at: formatDateTime(limit.resetsAt) })}
					</span>
				)}
			</div>
		</div>
	);
}

function Quota({
	quota,
}: {
	quota?: Schemas["ProviderLoginQuota"];
}): ReactNode {
	const { t } = useTranslation();
	if (!quota)
		return <EmptyLine>{t("providerLogins.quotaUnavailable")}</EmptyLine>;
	return (
		<div className="flex flex-col gap-3 break-words text-[13px] text-muted tabular-nums">
			<div className="flex flex-wrap gap-x-3 gap-y-1">
				{quota.plan && (
					<span className="font-medium text-fg">
						{t("providerLogins.plan", { plan: quota.plan })}
					</span>
				)}
				{quota.availableResets !== undefined && (
					<span>
						{t("providerLogins.available", { n: quota.availableResets })}
					</span>
				)}
				{quota.redeemableResets !== undefined && (
					<span>
						{t("providerLogins.redeemable", { n: quota.redeemableResets })}
					</span>
				)}
			</div>
			{quota.limits.map((limit) => (
				<Limit key={`${limit.label}/${limit.window}`} limit={limit} />
			))}
			<p className="text-xs">
				{t("providerLogins.updated", { at: formatDateTime(quota.fetchedAt) })}
			</p>
		</div>
	);
}

function Account({
	account,
	disabled,
	remove,
}: {
	account: Schemas["ProviderLoginAccount"];
	disabled: boolean;
	remove: () => void;
}): ReactNode {
	const { t } = useTranslation();
	const now = Date.now();
	const title =
		account.email ||
		account.accountId ||
		t("providerLogins.credential", { id: account.id });
	const blocked = account.blockedUntil && account.blockedUntil > now;
	const expired = account.expiresAt !== undefined && account.expiresAt <= now;
	const state = account.disabled
		? "disabled"
		: blocked
			? "blocked"
			: expired
				? "expired"
				: "connected";
	return (
		<GroupRow
			icon="user"
			title={<span className="break-all">{title}</span>}
			meta={
				<>
					<span>
						{account.type === "api_key"
							? "API Key"
							: account.type === "oauth"
								? "OAuth"
								: account.type}
					</span>
					{account.orgName && (
						<span className="break-all">{account.orgName}</span>
					)}
					{account.accountId && account.email && (
						<span className="break-all font-mono text-xs">
							{account.accountId}
						</span>
					)}
					{account.blockedUntil !== undefined && blocked && (
						<span>
							{t("providerLogins.blockedUntil", {
								at: formatDateTime(account.blockedUntil),
							})}
						</span>
					)}
					{account.expiresAt !== undefined && (
						<span>
							{t("providerLogins.validUntil", {
								at: formatDateTime(account.expiresAt),
							})}
						</span>
					)}
				</>
			}
			trailing={
				<>
					<StatusText tone={state === "connected" ? "ok" : "warn"}>
						{t(`providerLogins.${state}`)}
					</StatusText>
					{!account.disabled && (
						<Button
							size="sm"
							disabled={disabled}
							onClick={async () => {
								if (
									await confirmAction({
										title: t("providerLogins.confirm", { account: title }),
										body: t("providerLogins.consequence"),
										action: t("providerLogins.signOut"),
										danger: true,
									})
								)
									remove();
							}}
						>
							{t("providerLogins.signOut")}
						</Button>
					)}
				</>
			}
		>
			{!account.disabled && <Quota quota={account.quota} />}
		</GroupRow>
	);
}

function Models({
	status,
}: {
	status: Schemas["ProviderLoginStatus"];
}): ReactNode {
	const { t } = useTranslation();
	if (
		!status.models.length &&
		!status.accounts.some((account) => !account.disabled)
	)
		return null;
	return (
		<Group
			id="provider-models"
			title={t("providerLogins.models")}
			meta={status.models.length || undefined}
		>
			{status.models.length === 0 ? (
				<GroupPanel>
					<p className="text-muted text-sm">
						{t("providerLogins.loadingModels")}
					</p>
				</GroupPanel>
			) : (
				<GroupList>
					{status.models.map((model) => {
						const selector = `${status.provider}/${model.id}`;
						return (
							<GroupRow
								key={`${selector}/${model.kind}`}
								title={
									<span className="break-all">{model.name || model.id}</span>
								}
								meta={
									<>
										<span className="break-all font-mono text-xs">
											{selector}
										</span>
										<CopyButton text={selector} />
									</>
								}
								trailing={
									<div className="flex max-w-48 flex-col items-end gap-1 break-words text-right text-muted text-xs">
										<span className="font-medium text-fg">
											{t(`providerLogins.kind.${model.kind}`, {
												defaultValue: model.kind,
											})}
										</span>
										{model.contextWindow !== undefined && (
											<span>
												{t("providerLogins.context", {
													n: formatTokens(model.contextWindow),
												})}
											</span>
										)}
										{model.input?.length ? (
											<span>
												{t("providerLogins.input", {
													types: model.input.join(", "),
												})}
											</span>
										) : null}
									</div>
								}
							/>
						);
					})}
				</GroupList>
			)}
		</Group>
	);
}

function ManagedSettings({
	provider,
	name,
}: {
	provider: ManagedProvider;
	name: string;
}): ReactNode {
	const { t } = useTranslation();
	const q = useProviderLogins();
	const refresh = useRefreshProviderLogins();
	const logout = useDeleteProviderAccount();
	const status = q.data?.providers.find((p) => p.provider === provider);
	const working = refresh.isPending || logout.isPending;
	return (
		<>
			<Group
				title={provider === "stencil" ? "Stencil (omp pass)" : name}
				tip={t("providerLogins.intro")}
			>
				<GroupPanel>
					{provider !== "stencil" && (
						<p className="text-[13px] text-fg">
							{t(`providerLogins.about.${provider}`)}
						</p>
					)}
					<ProviderLoginActions
						provider={provider}
						name={name}
						disabled={working || !status}
					/>
				</GroupPanel>
				{status?.shadowed && (
					<Callout tone="warn" role="alert">
						{t("providerLogins.shadowed", { provider })}
					</Callout>
				)}
			</Group>
			<Group
				id="provider-accounts"
				title={t("providerLogins.accounts")}
				action={
					<Button
						size="sm"
						busy={q.isFetching || refresh.isPending}
						disabled={working || q.isPending}
						onClick={() => refresh.mutate()}
					>
						{t("providerLogins.refresh")}
					</Button>
				}
			>
				<LoadError query={q} />
				<ErrorText error={refresh.error || logout.error} />
				{q.isPending && <Skeleton count={1} />}
				{status &&
					(status.accounts.length ? (
						<GroupList>
							{status.accounts.map((account) => (
								<Account
									key={account.id}
									account={account}
									disabled={working}
									remove={() => logout.mutate({ provider, id: account.id })}
								/>
							))}
						</GroupList>
					) : (
						<GroupPanel>
							<StatusText tone="neutral">
								{t("providerLogins.empty")}
							</StatusText>
						</GroupPanel>
					))}
			</Group>
			{status && <Models status={status} />}
		</>
	);
}

export default function ProviderLoginsSettings(): ReactNode {
	const { t } = useTranslation();
	const navigate = useNavigate();
	const [params] = useSearchParams();
	const selected =
		providers.find((p) => p.id === params.get("provider")) ?? providers[0];
	return (
		<div className="@container flex min-w-0 flex-col gap-6">
			<nav
				aria-label={t("providerLogins.provider")}
				className="grid grid-cols-2 @lg:grid-cols-5 gap-1 rounded-[15px] bg-inset p-1"
			>
				{providers.map(({ id, name }) => (
					<Link
						key={id}
						to={`?provider=${id}`}
						replace
						onClick={(e) => {
							// 只改查询参数，`LeaveGuard` 不拦；换供应商会卸载当前的表单
							if (selected.id === id || !hasRegisteredUnsaved()) return;
							e.preventDefault();
							leaveThen(t, () =>
								navigate(`?provider=${id}`, { replace: true }),
							);
						}}
						aria-current={selected.id === id ? "page" : undefined}
						className={`flex min-h-10 items-center justify-center rounded-[11px] px-1 text-center text-[13px] ${selected.id === id ? "bg-panel font-semibold text-fg shadow-sm" : "font-medium text-muted hover:bg-hover"} @max-lg:last:col-span-2`}
					>
						{name || t("relayQuota.tab")}
					</Link>
				))}
			</nav>
			{selected.id === "antigravity" ? (
				<Suspense fallback={<Spinner />}>
					<AntigravitySettings />
				</Suspense>
			) : selected.id === "custom" ? (
				<Suspense fallback={<Spinner />}>
					<RelayQuotaSettings />
				</Suspense>
			) : (
				<ManagedSettings
					key={selected.id}
					provider={selected.id}
					name={selected.name}
				/>
			)}
		</div>
	);
}
