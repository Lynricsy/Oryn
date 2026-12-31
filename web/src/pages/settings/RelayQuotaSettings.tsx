/**
 * 设置 → 供应商登录 → 自定义：models.yml 里各供应商（反代）的订阅额度从哪来、给哪些模型用。
 * 只有这里看得出额度的来源；额度页和输入框底部与直接登录的一个样子。弹窗开着哪个写在地址的 `quota` 里，好从别处直达。
 */
import type { TFunction } from "i18next";
import { type ReactNode, useState } from "react";
import { useTranslation } from "react-i18next";
import { Link, useSearchParams } from "react-router";
import { useAntigravity } from "../../api/antigravity-queries";
import { ApiError } from "../../api/client";
import { useModelCatalog } from "../../api/model-catalog-queries";
import { useProviderLogins } from "../../api/provider-login-queries";
import {
	type RelayQuota,
	type RelayQuotaAccount,
	type RelayQuotaReading,
	useRefreshRelayQuotas,
	useRelayQuotas,
	useSaveRelayQuota,
	useTryRelayQuota,
} from "../../api/relay-quota-queries";
import {
	AccountCard,
	QUOTA_COLUMNS,
	QuotaLogo,
	quotaPercent,
} from "../../components/stats/quota/AccountCard";
import {
	LEVEL_TEXT,
	levelOf,
	urgency,
} from "../../components/stats/quota/quota";
import {
	alsoSignedIn,
	bindingOf,
	type ProviderModels,
	providerModels,
	relayAccounts,
} from "../../components/stats/quota/relay";
import { viewQuota } from "../../components/stats/quota/useQuota";
import { CopyButton } from "../../components/ui/CopyButton";
import { Badge } from "../../components/ui/data";
import { Icon } from "../../components/ui/icons";
import { ModelLogo } from "../../components/ui/ModelLogo";
import {
	Button,
	Dialog,
	ErrorText,
	IconButton,
	Spinner,
	TextInput,
} from "../../components/ui/primitives";
import { EmptyLine, LoadError, Skeleton } from "../../components/ui/QueryState";
import { Segmented } from "../../components/ui/Segmented";
import {
	FormField,
	Group,
	GroupList,
	GroupPanel,
} from "../../components/ui/workbench";
import { useSharedClock } from "../../lib/clock";
import { relayQuotaPrompt } from "./relay-quota-prompt";

type Mode = RelayQuota["mode"];
const MODES = [
	"auto",
	"url",
	"sub2api",
	"off",
] as const satisfies readonly Mode[];

export default function RelayQuotaSettings(): ReactNode {
	const { t } = useTranslation();
	const [params, setParams] = useSearchParams();
	const q = useRelayQuotas();
	const refresh = useRefreshRelayQuotas();
	const catalog = useModelCatalog();
	const models = (p: string) => providerModels(catalog.data?.models ?? [], p);
	const show = (p?: string) =>
		setParams(p ? { provider: "custom", quota: p } : { provider: "custom" }, {
			replace: true,
		});
	const open = q.data?.providers.find(
		(p) => p.provider === params.get("quota"),
	);
	return (
		<Group
			title={t("providerLogins.accounts")}
			action={
				<Button
					size="sm"
					busy={q.isFetching || refresh.isPending}
					disabled={q.isPending}
					onClick={() => refresh.mutate()}
				>
					{t("providerLogins.refresh")}
				</Button>
			}
		>
			<LoadError query={q} />
			<ErrorText error={refresh.error} />
			{q.isPending && <Skeleton count={3} />}
			{q.data?.providers.length === 0 && (
				<GroupPanel>
					<p className="flex gap-2 text-muted text-sm">
						{t("relayQuota.empty")}
						<Link
							to="/settings/agent-config"
							className="font-medium text-accent hover:underline"
						>
							{t("relayQuota.emptyLink")}
						</Link>
					</p>
				</GroupPanel>
			)}
			{q.data && q.data.providers.length > 0 && (
				<GroupList>
					{q.data.providers.map((p) => (
						<ProviderRow
							key={p.provider}
							q={p}
							models={models(p.provider)}
							ready={catalog.data !== undefined}
							onOpen={() => show(p.provider)}
						/>
					))}
				</GroupList>
			)}
			{open && (
				<QuotaDialog
					key={open.provider}
					q={open}
					models={models(open.provider)}
					onClose={() => show()}
				/>
			)}
		</Group>
	);
}

function sourceOf(q: Pick<RelayQuota, "mode" | "reading">) {
	return q.mode === "auto" ? q.reading.source : q.mode;
}

function ProviderRow({
	q,
	models,
	ready,
	onOpen,
}: {
	q: RelayQuota;
	models: ProviderModels;
	/** 模型目录读到了；没读到时不能说「没对上」 */
	ready: boolean;
	onOpen: () => void;
}): ReactNode {
	const { t } = useTranslation();
	const now = useSharedClock(60_000);
	const source = sourceOf(q);
	const accounts =
		source === "off"
			? []
			: relayAccounts(q.provider, q.reading).map((a) => viewQuota(a, now));
	const lost = ready
		? q.reading.accounts.filter((a) => bindingOf(q, a).list.length === 0).length
		: 0;
	return (
		<li>
			<button
				type="button"
				data-relay={q.provider}
				onClick={onOpen}
				className="focus-inset-ring grid min-h-14 w-full grid-cols-[minmax(0,1fr)_auto_14px] items-center gap-x-3 gap-y-1 py-2.5 pr-3 pl-4 text-left transition-colors duration-150 hover:bg-raised @xl:grid-cols-[minmax(0,1fr)_auto_auto_14px]"
			>
				<span className="min-w-0">
					<span className="block truncate font-[550] text-fg text-sm">
						{q.provider}
					</span>
					<span className="block truncate text-faint text-xs">
						{q.host}
						{ready && ` · ${t("relayQuota.models", { n: models.total })}`}
					</span>
				</span>
				<span className="flex flex-wrap items-center gap-x-3 gap-y-1 text-xs @max-xl:col-span-3 @max-xl:row-start-2 @max-xl:empty:hidden">
					{accounts.map((a) => {
						const w = a.windows
							.filter((x) => x.used !== undefined)
							.toSorted(
								(x, y) =>
									urgency(y.outlook, y.used) - urgency(x.outlook, x.used),
							)[0];
						const level = w && levelOf(w);
						return (
							<span
								key={a.key}
								title={a.who || a.name}
								className={`inline-flex items-center gap-1 tabular-nums ${a.stale ? "opacity-60" : ""} ${level && level !== "ok" ? LEVEL_TEXT[level] : "text-muted"}`}
							>
								<QuotaLogo logo={a.logo} size={14} />
								{w?.used !== undefined && w.outlook.kind !== "reset"
									? quotaPercent(w.used)
									: "–"}
							</span>
						);
					})}
					{accounts.length > 0 && lost > 0 && (
						<Badge tone="warn">
							{accounts.length > 1
								? t("relayQuota.unboundN", { n: lost })
								: t("relayQuota.unbound")}
						</Badge>
					)}
				</span>
				<span className="flex justify-end @max-xl:col-start-2 @max-xl:row-start-1">
					{q.checking && q.reading.readAt === undefined ? (
						<span className="inline-flex items-center gap-1.5 text-faint text-xs">
							<Spinner size={12} />
							{t("relayQuota.checking")}
						</span>
					) : q.reading.error && source !== "none" && source !== "off" ? (
						<Badge tone="warn">{errorName(q.reading, t)}</Badge>
					) : (
						<Badge>{t(`relayQuota.source.${source}`)}</Badge>
					)}
				</span>
				<Icon
					name="chevronRight"
					size={14}
					aria-hidden
					className="text-faint @max-xl:col-start-3 @max-xl:row-start-1"
				/>
			</button>
		</li>
	);
}

/** 令牌只跟着填写时的那个地址走：协议、主机、端口都一样，和控制面同一个口径 */
function originOf(url: string): string {
	try {
		return new URL(url.trim()).origin;
	} catch {
		return "";
	}
}

/** 地址里的主机与端口；还没写完整时为空 */
function hostOf(url: string): string {
	try {
		return new URL(url.trim()).host;
	} catch {
		return "";
	}
}

function QuotaDialog({
	q,
	models,
	onClose,
}: {
	q: RelayQuota;
	models: ProviderModels;
	onClose: () => void;
}): ReactNode {
	const { t, i18n } = useTranslation();
	const [mode, setMode] = useState<Mode>(q.mode);
	const [url, setUrl] = useState(q.url);
	/** 手上填的令牌，和填它时的地址；先填令牌后填地址的，离开地址框时才定下来 */
	const [typed, setTyped] = useState({ token: "", origin: "" });
	const [tried, setTried] = useState<RelayQuotaReading>();
	const [bindings, setBindings] = useState(q.bindings);
	/** 第二页：给这个账号挑模型 */
	const [picking, setPicking] = useState<string>();

	const origin = originOf(url);
	// 给别的地址填的不带过去，地址改回来又有
	const token =
		!typed.origin || typed.origin === origin ? typed.token.trim() : "";
	// 换了来源或地址，之前读到的就不是这一份了
	const typing = mode === "url" || mode === "sub2api";
	const same = mode === q.mode && (!typing || (url.trim() === q.url && !token));
	const reading = tried ?? (same && mode !== "off" ? q.reading : undefined);
	const host = hostOf(url);
	// 存着的令牌只跟着原来的来源和地址走
	const kept =
		q.hasToken && mode === q.mode && host !== "" && origin === originOf(q.url);
	/** 够不够去读：sub2api 一定要密钥 */
	const ready = !typing || (host !== "" && (mode === "url" || token || kept));
	const draft = { ...q, mode, bindings, reading: reading ?? q.reading };
	const accounts = reading?.accounts ?? [];

	const body = {
		mode,
		...(typing && {
			url: url.trim(),
			// 没填：同一个地址用存着的，换了就不带
			...(token || !kept ? { token } : {}),
		}),
	};
	/** 主人填的地址不自动对，先替主人选好同一家的，保存就算确认 */
	const suggested = (a: RelayQuotaAccount) =>
		typing && !bindings[a.key] ? a.auto : undefined;
	/** 已经认出不是受限的，不能存 */
	const refused =
		reading?.error?.code === "not_scoped" ||
		reading?.error?.code === "full_access";
	const save = useSaveRelayQuota(q.provider, () => ({
		...body,
		bindings: {
			...bindings,
			...Object.fromEntries(
				accounts.flatMap((a) => {
					const s = suggested(a);
					return s ? [[a.key, s]] : [];
				}),
			),
		},
	}));
	const attempt = useTryRelayQuota(q.provider, () => body);
	const run = () => {
		setTried(undefined);
		attempt.mutate(undefined, { onSuccess: setTried });
	};
	/** 改了来源、地址或令牌：手上和路上的结果都不是这一份的了 */
	const stale = () => {
		attempt.reset();
		save.reset();
		setTried(undefined);
	};
	const change = (next: Mode) => {
		stale();
		setMode(next);
		// 各来源的地址和令牌不通用；sub2api 多半就是这个供应商自己
		setUrl(next === q.mode ? q.url : next === "sub2api" ? q.origin : "");
		setTyped({ token: "", origin: "" });
	};
	const bind = (key: string, list: string[] | undefined) =>
		setBindings((b) => {
			const { [key]: _, ...rest } = b;
			return list ? { ...rest, [key]: list } : rest;
		});
	const chosen = (a: RelayQuotaAccount) =>
		suggested(a) ?? bindingOf(draft, a).list;

	const picked = accounts.find((a) => a.key === picking);
	if (picked)
		return (
			<PickDialog
				name={
					relayAccounts(q.provider, { ...draft.reading, accounts: [picked] })[0]
						?.name ?? picked.name
				}
				models={models}
				list={chosen(picked)}
				onChange={(list) => bind(picked.key, list)}
				onBack={() => setPicking(undefined)}
				onClose={onClose}
			/>
		);
	const title = t("relayQuota.title", { name: q.provider });
	const source = reading?.source ?? "none";
	const bare = mode === "auto" && source === "none";
	return (
		<Dialog
			open
			title={title}
			onClose={onClose}
			header={
				<>
					<h2 className="truncate pt-0.5 font-semibold text-base text-fg tracking-tight">
						{title}
					</h2>
					<p className="truncate text-faint text-xs">{q.host}</p>
				</>
			}
			footer={
				<>
					{bare && (
						<span className="mr-auto">
							<CopyButton
								text={relayQuotaPrompt(i18n.language)}
								label={t("relayQuota.prompt")}
							/>
						</span>
					)}
					<Button onClick={onClose}>{t("common.cancel")}</Button>
					<Button
						variant="primary"
						busy={save.isPending}
						disabled={!ready || refused}
						onClick={() =>
							save.mutate(undefined, {
								onSuccess: onClose,
								// 没试就存、被服务端拦下的：和「试一下」一样写在结果里
								onError: (e) => setTried(refusal(e)),
							})
						}
					>
						{t("common.save")}
					</Button>
				</>
			}
		>
			<div className="@container flex flex-col gap-4 pb-1">
				<Segmented<Mode>
					label={t("relayQuota.from")}
					value={mode}
					options={MODES}
					attr="data-mode"
					text={(m) => t(`relayQuota.mode.${m}`)}
					onChange={change}
				/>
				{mode === "auto" && (
					<div className="flex flex-col gap-1.5">
						<div className="flex min-h-8 items-center gap-2 text-sm">
							<Badge>{t(`relayQuota.source.${source}`)}</Badge>
							<span className="min-w-0 flex-1 truncate text-muted text-xs">
								{(source === "contract" ||
									source === "codex_lb" ||
									source === "headers") &&
									t(`relayQuota.how.${source}`)}
							</span>
							<TryButton busy={attempt.isPending} onClick={run} />
						</div>
						<p className="text-faint text-xs">
							{t("relayQuota.keySent", { host: q.host })}
						</p>
					</div>
				)}
				{typing && (
					<>
						<FormField label={t("relayQuota.url")}>
							{(control) => (
								<TextInput
									{...control}
									type="url"
									inputMode="url"
									autoComplete="off"
									spellCheck={false}
									value={url}
									placeholder={t(
										mode === "url"
											? "relayQuota.urlHint"
											: "relayQuota.sub2api.urlHint",
									)}
									onChange={(e) => {
										setUrl(e.target.value);
										stale();
									}}
									onBlur={() =>
										setTyped((v) => (v.origin ? v : { ...v, origin }))
									}
								/>
							)}
						</FormField>
						<FormField
							label={t(
								mode === "url" ? "relayQuota.token" : "relayQuota.sub2api.key",
							)}
							tip={
								mode === "sub2api" ? t("relayQuota.sub2api.make") : undefined
							}
						>
							{(control) => (
								<TextInput
									{...control}
									type="password"
									autoComplete="off"
									value={token && typed.token}
									placeholder={t(
										kept
											? "relayQuota.tokenKept"
											: mode === "url"
												? "relayQuota.tokenEmpty"
												: "relayQuota.sub2api.keyHint",
									)}
									onChange={(e) => {
										setTyped({ token: e.target.value, origin });
										stale();
									}}
								/>
							)}
						</FormField>
						<div className="-mt-1.5 flex items-center gap-3">
							<p className="min-w-0 flex-1 text-pretty text-faint text-xs">
								{mode === "sub2api"
									? t(
											host
												? "relayQuota.sub2api.sent"
												: "relayQuota.sub2api.scope",
											{ host },
										)
									: host
										? t("relayQuota.tokenSent", { host })
										: t("relayQuota.tokenNever")}
							</p>
							<TryButton
								busy={attempt.isPending}
								disabled={mode === "sub2api" ? !ready : !url.trim()}
								onClick={run}
							/>
						</div>
					</>
				)}
				<ErrorText
					error={attempt.error ?? (refusal(save.error) ? null : save.error)}
				/>
				{attempt.isPending ? (
					<Result>
						<p className="flex items-center gap-2 text-muted text-xs">
							<Spinner size={13} />
							{t("relayQuota.checking")}
						</p>
					</Result>
				) : (
					reading && (
						<Reading
							q={q}
							host={mode === "auto" ? q.host : host}
							reading={reading}
							quiet={!tried && source === "none"}
							binder={(a) => (
								<BindRow
									models={models}
									list={chosen(a)}
									auto={!bindings[a.key] && !typing}
									own={bindings[a.key] !== undefined}
									canAuto={!typing && a.auto !== undefined}
									onChange={(list) => bind(a.key, list)}
									onMore={() => setPicking(a.key)}
								/>
							)}
						/>
					)
				)}
			</div>
		</Dialog>
	);
}

function TryButton(props: {
	busy: boolean;
	disabled?: boolean;
	onClick: () => void;
}): ReactNode {
	const { t } = useTranslation();
	return (
		<Button size="sm" {...props}>
			{t("relayQuota.try")}
		</Button>
	);
}

function Result({ children }: { children: ReactNode }): ReactNode {
	return (
		<div
			role="status"
			className="flex flex-col items-start gap-2 rounded-md bg-inset px-3.5 py-3"
		>
			{children}
		</div>
	);
}

/** 读到的结果：出错原因、写错的字段，和每个账号的额度（与额度页同一张卡）。 */
function Reading({
	q,
	host,
	reading,
	quiet,
	binder,
}: {
	q: RelayQuota;
	/** 读的是哪个地址 */
	host: string;
	reading: RelayQuotaReading;
	/** 平时没有额度不算出错，不写原因 */
	quiet: boolean;
	binder: (a: RelayQuotaAccount) => ReactNode;
}): ReactNode {
	const { t } = useTranslation();
	const now = useSharedClock(60_000);
	const logins = useProviderLogins();
	const agy = useAntigravity();
	const signedIn =
		agy.data?.account.state === "ok" ? agy.data.account.email : undefined;
	const wrong = reading.issues.filter(
		(i) => i.code !== "looks_fraction" && i.code !== "mixed_accounts",
	);
	const unit = reading.issues.filter((i) => i.code === "looks_fraction");
	const mixed = reading.issues.some((i) => i.code === "mixed_accounts");
	const views = relayAccounts(q.provider, reading);
	const e = reading.error;
	return (
		<>
			{e && !quiet && (
				<Result>
					<div className="flex flex-wrap items-center gap-x-2 gap-y-1 text-muted text-xs">
						<Badge tone="err">{errorName(reading, t)}</Badge>
						<span className="min-w-0 break-words">
							{errorDetail(reading, host, t)}
						</span>
					</div>
				</Result>
			)}
			{wrong.length > 0 && (
				<Issues title={t("relayQuota.issue.title")} tone="err" issues={wrong} />
			)}
			{unit.length > 0 && (
				<Issues title={t("relayQuota.issue.unit")} tone="warn" issues={unit} />
			)}
			{mixed && (
				<Result>
					<Badge tone="warn">{t("relayQuota.issue.mixed")}</Badge>
					<p className="text-pretty text-muted text-xs">
						{t("relayQuota.issue.mixedBody")}
					</p>
				</Result>
			)}
			{views.length > 0 ? (
				<div
					className={`stats-viz ${QUOTA_COLUMNS} divide-y divide-border rounded-md bg-[var(--stats-card)] px-3.5`}
				>
					{views.map((a, i) => {
						const raw = reading.accounts[i];
						return (
							raw && (
								<div
									key={a.key}
									className="col-span-full grid grid-cols-subgrid py-3 *:col-span-full"
								>
									<AccountCard
										// 已经在设置里，不再给「看设置」
										a={{ ...viewQuota(a, now), settings: "" }}
										now={now}
										show="used"
										twin
										note={
											alsoSignedIn(raw, logins.data, signedIn)
												? t("relayQuota.duplicate")
												: undefined
										}
										aligned
									/>
									{binder(raw)}
								</div>
							)
						);
					})}
				</div>
			) : (
				!e &&
				!mixed &&
				wrong.length === 0 &&
				!quiet && <EmptyLine>{t("relayQuota.none")}</EmptyLine>
			)}
		</>
	);
}

/** 只在读的那台机器上通的地址 */
const LOOPBACK = /^(localhost|127\.[\d.]+|\[::1\])(:|$)/;

/** sub2api 填的是管理密钥，同样的状态码要说另一句 */
const SUB2API_OWN = ["unauthorized", "not_found", "no_key"] as const;
const ownOf = (r: Pick<RelayQuotaReading, "source" | "error">) =>
	r.source === "sub2api"
		? SUB2API_OWN.find((c) => c === r.error?.code)
		: undefined;

/** 存的时候服务端确认密钥没通过：错误码是 `relay_` 加读数里的码 */
function refusal(e: unknown): RelayQuotaReading | undefined {
	if (!(e instanceof ApiError && e.code.startsWith("relay_"))) return undefined;
	const code = e.code.slice("relay_".length) as NonNullable<
		RelayQuotaReading["error"]
	>["code"];
	return { source: "sub2api", accounts: [], issues: [], error: { code } };
}

function errorName(
	r: Pick<RelayQuotaReading, "source" | "error">,
	t: TFunction,
): string {
	const own = ownOf(r);
	if (own) return t(`relayQuota.sub2api.error.${own}`);
	return r.error ? t(`relayQuota.error.${r.error.code}`) : "";
}

function errorDetail(r: RelayQuotaReading, host: string, t: TFunction): string {
	const own = ownOf(r);
	if (own) return t(`relayQuota.sub2api.errorDetail.${own}`);
	const e = r.error;
	if (!e) return "";
	switch (e.code) {
		case "unreachable":
			return t(
				`relayQuota.errorDetail.${LOOPBACK.test(host) ? "loopback" : "unreachable"}`,
				{ host },
			);
		case "unknown_host":
			return t("relayQuota.errorDetail.unknown_host", { host });
		case "redirect":
			return e.host
				? t("relayQuota.errorDetail.redirect", { host: e.host })
				: "";
		case "tls":
		case "timeout":
		case "incomplete":
		case "too_large":
		case "insecure_url":
		case "no_key":
		case "not_scoped":
		case "full_access":
		case "missing_permission":
		case "no_accounts":
			return t(`relayQuota.errorDetail.${e.code}`);
		default:
			return e.status
				? t("relayQuota.errorDetail.status", { status: e.status })
				: "";
	}
}

function Issues({
	title,
	tone,
	issues,
}: {
	title: string;
	tone: "err" | "warn";
	issues: RelayQuotaReading["issues"];
}): ReactNode {
	const { t } = useTranslation();
	return (
		<Result>
			<Badge tone={tone}>{title}</Badge>
			<ul className="flex flex-col gap-1.5 text-muted text-xs">
				{issues.map((i) => (
					<li key={`${i.path}/${i.code}`} className="break-words">
						<code className="mr-1.5 text-fg">
							{i.path || t("relayQuota.issue.whole")}
						</code>
						{issueText(i, t)}
					</li>
				))}
			</ul>
		</Result>
	);
}

function issueText(
	i: RelayQuotaReading["issues"][number],
	t: TFunction,
): string {
	if (i.code === "looks_fraction") {
		const n = Number(i.got);
		return t("relayQuota.issue.looks_fraction", {
			got: i.got,
			as: n,
			meant: Number((n * 100).toPrecision(6)),
		});
	}
	if (i.code === "mixed_accounts") return t("relayQuota.issue.mixed");
	const want = t(`relayQuota.issue.${i.code}`);
	return i.got ? t("relayQuota.issue.got", { want, got: i.got }) : want;
}

// ---------------------------------------------------------------- 给哪些模型用

/** 选项一多就只留最常用的几家，其余进第二页搜 */
const INLINE = 8;
const TOP = 5;

function bindingName(
	list: readonly string[],
	models: ProviderModels,
	t: TFunction,
): string {
	if (list.length === 0) return t("relayQuota.bind.pick");
	if (list.includes("*")) return t("relayQuota.bind.all", { n: models.total });
	const parts = list.map((v) => {
		const f = models.families.find((x) => `brand:${x.brand}` === v);
		return f
			? {
					n: f.count,
					text: t("relayQuota.bind.count", { name: f.name, n: f.count }),
				}
			: { n: 1, text: v.slice(v.indexOf(":") + 1) };
	});
	return parts.length > 2
		? t("relayQuota.bind.some", { n: parts.reduce((s, p) => s + p.n, 0) })
		: parts.map((p) => p.text).join("、");
}

const revealed = (el: HTMLElement | null) =>
	el?.scrollIntoView?.({ block: "nearest" });

function toggled(list: readonly string[], v: string): string[] {
	if (list.includes(v)) return list.filter((x) => x !== v);
	return v === "*" ? ["*"] : [...list.filter((x) => x !== "*"), v];
}

function BindRow({
	models,
	list,
	auto,
	own,
	canAuto,
	onChange,
	onMore,
}: {
	models: ProviderModels;
	list: string[];
	/** 现在的选择是自动对上的 */
	auto: boolean;
	own: boolean;
	canAuto: boolean;
	onChange: (list: string[] | undefined) => void;
	onMore: () => void;
}): ReactNode {
	const { t } = useTranslation();
	const [open, setOpen] = useState(false);
	const total = models.families.length + models.odd.length;
	const many = total > INLINE;
	const families = many
		? models.families.filter(
				(f, i) => i < TOP || list.includes(`brand:${f.brand}`),
			)
		: models.families;
	const odd = models.odd.filter((m) => !many || list.includes(`model:${m}`));
	return (
		<div className="mt-2 text-xs">
			<div className="flex min-w-0 items-center gap-2">
				<button
					type="button"
					data-bind=""
					aria-expanded={open}
					onClick={() => setOpen(!open)}
					className="tap -ml-2 inline-flex h-7 min-w-0 items-center gap-1.5 rounded-sm px-2 transition-colors duration-150 hover:bg-hover"
				>
					<span className="shrink-0 text-faint">
						{t("relayQuota.bind.for")}
					</span>
					<span className="min-w-0 truncate font-medium text-fg">
						{bindingName(list, models, t)}
					</span>
					<Icon
						name="chevronDown"
						size={12}
						aria-hidden
						className={`shrink-0 text-faint transition-transform duration-150 ${open ? "rotate-180" : ""}`}
					/>
				</button>
				{list.length === 0 ? (
					<Badge tone="warn">{t("relayQuota.unbound")}</Badge>
				) : (
					auto && (
						<span className="shrink-0 text-faint">
							{t("relayQuota.bind.auto")}
						</span>
					)
				)}
			</div>
			{open && (
				<fieldset
					// 在弹窗最下面展开时，选项不能藏在按钮后面
					ref={revealed}
					className="m-0 mt-1.5 flex min-w-0 scroll-mb-3 flex-wrap gap-1.5 border-0 p-0"
				>
					<legend className="sr-only">{t("relayQuota.bind.label")}</legend>
					{canAuto && (
						<Chip on={!own} onClick={() => onChange(undefined)}>
							{t("relayQuota.bind.auto")}
						</Chip>
					)}
					<Chip
						on={own && list.includes("*")}
						onClick={() => onChange(toggled(list, "*"))}
					>
						{t("relayQuota.bind.all", { n: models.total })}
					</Chip>
					{families.map((f) => (
						<Chip
							key={f.brand}
							on={list.includes(`brand:${f.brand}`)}
							onClick={() => onChange(toggled(list, `brand:${f.brand}`))}
						>
							<ModelLogo provider={f.brand} size={13} />
							{f.name}
							<span className="text-faint">
								{t("relayQuota.bind.countOnly", { n: f.count })}
							</span>
						</Chip>
					))}
					{odd.map((m) => (
						<Chip
							key={m}
							on={list.includes(`model:${m}`)}
							onClick={() => onChange(toggled(list, `model:${m}`))}
						>
							<span className="min-w-0 truncate">{m}</span>
						</Chip>
					))}
					{many && (
						<Button
							size="sm"
							icon="search"
							className="rounded-full!"
							onClick={onMore}
						>
							{t("relayQuota.bind.find")}
						</Button>
					)}
				</fieldset>
			)}
		</div>
	);
}

function Chip({
	on,
	onClick,
	children,
}: {
	on: boolean;
	onClick: () => void;
	children: ReactNode;
}): ReactNode {
	return (
		<button
			type="button"
			aria-pressed={on}
			onClick={onClick}
			className={`tap inline-flex h-7 max-w-full items-center gap-1.5 rounded-full px-2.5 ring-1 ring-inset transition-colors duration-150 ${on ? "bg-active font-medium text-fg ring-[var(--control-line)]" : "bg-panel text-muted ring-border hover:bg-hover hover:text-fg"}`}
		>
			{children}
		</button>
	);
}

/** 厂家和看不出厂家的名字很多时的第二页：搜索，勾选。 */
function PickDialog({
	name,
	models,
	list,
	onChange,
	onBack,
	onClose,
}: {
	name: string;
	models: ProviderModels;
	list: string[];
	onChange: (list: string[]) => void;
	onBack: () => void;
	onClose: () => void;
}): ReactNode {
	const { t } = useTranslation();
	const [find, setFind] = useState("");
	const needle = find.trim().toLowerCase();
	const hit = (s: string) => s.toLowerCase().includes(needle);
	const families = models.families.filter((f) => hit(f.name));
	const odd = models.odd.filter(hit);
	const title = t("relayQuota.bind.pageTitle", { name });
	const row = (v: string, label: string, logo?: string, count?: number) => {
		const on = list.includes(v);
		return (
			<button
				key={v}
				type="button"
				aria-pressed={on}
				onClick={() => onChange(toggled(list, v))}
				className="focus-inset-ring flex min-h-9 w-full items-center gap-2 rounded-sm px-2.5 text-left text-sm transition-colors duration-150 hover:bg-hover"
			>
				{logo && <ModelLogo provider={logo} size={15} />}
				<span className="min-w-0 flex-1 truncate">{label}</span>
				{count !== undefined && (
					<span className="shrink-0 text-faint text-xs tabular-nums">
						{t("relayQuota.models", { n: count })}
					</span>
				)}
				<span className="w-4 shrink-0 text-fg">
					{on && <Icon name="check" size={15} aria-hidden />}
				</span>
			</button>
		);
	};
	return (
		<Dialog
			open
			title={title}
			onClose={onClose}
			header={
				<div className="flex min-w-0 items-start gap-2">
					<IconButton
						icon="chevronLeft"
						box="sm"
						label={t("common.back")}
						className="-ml-1.5"
						onClick={onBack}
					/>
					<div className="min-w-0">
						<h2 className="truncate pt-0.5 font-semibold text-base text-fg tracking-tight">
							{title}
						</h2>
						<p className="truncate text-faint text-xs">
							{list.length
								? bindingName(list, models, t)
								: t("relayQuota.bind.none")}
						</p>
					</div>
				</div>
			}
			footer={
				<Button variant="primary" onClick={onBack}>
					{t("relayQuota.bind.done")}
				</Button>
			}
		>
			<div className="flex h-[min(26rem,52dvh)] flex-col gap-2">
				<TextInput
					type="search"
					value={find}
					aria-label={t("relayQuota.bind.search")}
					placeholder={t("relayQuota.bind.search")}
					autoComplete="off"
					spellCheck={false}
					onChange={(e) => setFind(e.target.value)}
				/>
				<div className="-mx-2.5 min-h-0 flex-1 overflow-y-auto">
					{!needle &&
						row("*", t("relayQuota.bind.allModels"), undefined, models.total)}
					{families.length > 0 && (
						<h3 className="px-2.5 pt-3 pb-1 font-medium text-faint text-xs">
							{t("relayQuota.bind.byBrand")}
						</h3>
					)}
					{families.map((f) =>
						row(`brand:${f.brand}`, f.name, f.brand, f.count),
					)}
					{odd.length > 0 && (
						<h3 className="px-2.5 pt-3 pb-1 font-medium text-faint text-xs">
							{t("relayQuota.bind.odd")}
						</h3>
					)}
					{odd.map((m) => row(`model:${m}`, m))}
					{families.length + odd.length === 0 && (
						<EmptyLine>{t("relayQuota.bind.noMatch")}</EmptyLine>
					)}
				</div>
			</div>
		</Dialog>
	);
}
