/**
 * 设置 → 访问令牌（M38）：给外部集成用的 `oat_…` 令牌，只能经对外线程 API（`/api/v1/external/threads`）新建并跟踪受限线程。
 * 1. 令牌：分组右上「新建」→ 对话框（名称、作用域、项目、有效期）→ 同一对话框里一次性显示明文与复制钮，关掉后再也取不回，
 *    列表里只剩 `oat_…<hint>`。行 = 名称 · `oat_…hint`、作用域、项目、创建与到期、最近使用 · 状态（有效 / 已过期 / 已吊销）；
 *    有效的令牌悬停出现「吊销」（先确认）。限定项目的令牌在项目全被删除后明确标出「不能再用于任何项目」。
 * 2. 审计：按时间倒序分页，可按令牌筛选；只有摘要（长度与哈希前缀、被拒的方法与路径），不含消息正文。
 * 创建与吊销要求 5 分钟内验证过身份：服务端回 403 `reauth_required` 时走与账户页相同的重新验证，验证完重试一次。
 * 只接受完整网页会话：桌面壳的 App 会话与恢复会话管理不了，改为提示到浏览器里操作（同配对批准）。
 */
import { browserSupportsWebAuthn } from "@simplewebauthn/browser";
import { useQueryClient } from "@tanstack/react-query";
import { type ReactNode, useId, useState } from "react";
import { useTranslation } from "react-i18next";
import { Link } from "react-router";
import { ApiError, api, type Schemas, unwrap } from "../../api/client";
import {
	qk,
	useAccessTokenAudit,
	useAccessTokens,
	useMe,
	useProjects,
} from "../../api/queries";
import {
	type EnsureVerified,
	useCeremony,
	useEnsureVerified,
} from "../../components/settings/reauth";
import { CopyButton } from "../../components/ui/CopyButton";
import { Callout } from "../../components/ui/data";
import {
	Button,
	Checkbox,
	Dialog,
	ErrorText,
	Select,
	TextInput,
} from "../../components/ui/primitives";
import { LoadError, Skeleton } from "../../components/ui/QueryState";
import {
	FormField,
	Group,
	GroupList,
	GroupPanel,
	GroupRow,
	Reveal,
	StatusCell,
	StatusText,
} from "../../components/ui/workbench";
import { confirmAction } from "../../lib/confirm";
import { useDialogDraft } from "../../lib/dialog-draft";
import {
	formatDateTime,
	formatRelative,
	formatShortDateTime,
} from "../../lib/format";

type AccessToken = Schemas["AccessToken"];
type Scope = Schemas["AccessTokenScope"];
type AuditEntry = Schemas["AccessTokenAuditEntry"];

/** 作用域的显示顺序（也是新建表单里复选框的顺序）。 */
export const SCOPES: readonly Scope[] = [
	"threads:write",
	"threads.meta:read",
	"threads.contents:read",
];

/** 有效期下拉的可选天数；缺省 90（服务端 1–365，不提供永不过期）。 */
const EXPIRY_DAYS = ["7", "30", "90", "365"] as const;
type ExpiryDays = (typeof EXPIRY_DAYS)[number];

/** 令牌名称上限（去空白后），与服务端一致。 */
const NAME_MAX = 64;

/** 作用域 → i18n 键名（作用域本身含 `.` 与 `:`，不能直接作 i18next 的键）。 */
const SCOPE_KEY = {
	"threads:write": "write",
	"threads.meta:read": "metaRead",
	"threads.contents:read": "contentsRead",
} as const satisfies Record<Scope, string>;

/** 行说明里的分隔点 */
const SEP = (
	<span aria-hidden className="text-faint">
		·
	</span>
);

export type TokenStatus = "active" | "expired" | "revoked";

export function tokenStatus(tok: AccessToken, now = Date.now()): TokenStatus {
	if (tok.revokedAt !== undefined) return "revoked";
	return tok.expiresAt <= now ? "expired" : "active";
}

const STATUS_TONE = {
	active: "ok",
	expired: "neutral",
	revoked: "err",
} as const;

/**
 * 发起要求重新验证的请求：服务端回 403 `reauth_required` 时先验证（不看缓存的有效期），再重试一次。
 * 用户取消验证返回 null；其它错误照常抛出。
 */
async function withReauth<T>(
	ensureVerified: EnsureVerified,
	send: () => Promise<T>,
): Promise<T | null> {
	try {
		return await send();
	} catch (e) {
		if (!(e instanceof ApiError && e.code === "reauth_required")) throw e;
		if (!(await ensureVerified({ force: true }))) return null;
		return await send();
	}
}

function useFormatDay(): (ts: number) => string {
	const { i18n } = useTranslation();
	return (ts) =>
		new Intl.DateTimeFormat(i18n.language, { dateStyle: "medium" }).format(ts);
}

/** 项目 id → 名称（含已归档的查不到时退回 id）。 */
function useProjectNames(): (id: string) => string {
	const projects = useProjects();
	const names = new Map(
		(projects.data?.projects ?? []).map((p) => [p.id, p.name]),
	);
	return (id) => names.get(id) ?? id;
}

// ---------------------------------------------------------------- 新建 → 一次性明文

/** 新建对话框：先填表单，创建成功后原地换成一次性明文，关掉就再也看不到。 */
function CreateDialog({
	ensureVerified,
	onClose,
}: {
	ensureVerified: EnsureVerified;
	onClose: () => void;
}): ReactNode {
	const { t } = useTranslation();
	const qc = useQueryClient();
	const formId = useId();
	const projects = useProjects();
	const [name, setName] = useState("");
	const [scopes, setScopes] = useState<ReadonlySet<Scope>>(new Set(SCOPES));
	const [limitProjects, setLimitProjects] = useState(false);
	const [projectIds, setProjectIds] = useState<ReadonlySet<string>>(new Set());
	const [days, setDays] = useState<ExpiryDays>("90");
	const [created, setCreated] = useState<Schemas["AccessTokenCreated"] | null>(
		null,
	);
	const draft = {
		name,
		scopes: [...scopes].sort(),
		limitProjects,
		projectIds: [...projectIds].sort(),
		days,
	};
	const [blank] = useState(draft);
	// 建好以后表单就没用了，不再问
	const { dirty, leave } = useDialogDraft(
		created ? blank : draft,
		blank,
		onClose,
	);
	const op = useCeremony();
	const valid =
		name.trim() !== "" &&
		scopes.size > 0 &&
		(!limitProjects || projectIds.size > 0);
	const toggle = <T,>(set: ReadonlySet<T>, v: T, on: boolean): Set<T> => {
		const next = new Set(set);
		if (on) next.add(v);
		else next.delete(v);
		return next;
	};
	const submit = async () => {
		if (!valid || op.busy) return;
		const body: Schemas["AccessTokenCreate"] = {
			name: name.trim(),
			scopes: SCOPES.filter((s) => scopes.has(s)),
			expiresInDays: Number(days),
			...(limitProjects ? { projectIds: [...projectIds] } : {}),
		};
		await op.run(async () => {
			const res = await withReauth(ensureVerified, () =>
				unwrap(api.POST("/api/v1/access-tokens", { body })),
			);
			if (!res) return;
			setCreated(res);
			await qc.invalidateQueries({ queryKey: qk.accessTokens });
		});
	};
	const list = projects.data?.projects ?? [];
	return (
		<Dialog
			open
			unsaved={created ? undefined : dirty || op.busy}
			onClose={leave}
			title={t("accessTokens.createTitle")}
			footer={
				created ? (
					<Button variant="primary" onClick={onClose}>
						{t("accessTokens.done")}
					</Button>
				) : (
					<>
						<Button variant="ghost" onClick={leave}>
							{t("common.cancel")}
						</Button>
						<Button
							type="submit"
							form={formId}
							variant="primary"
							busy={op.busy}
							disabled={!valid}
						>
							{t("common.create")}
						</Button>
					</>
				)
			}
		>
			{created ? (
				<div data-testid="access-token-secret">
					<Callout
						tone="warn"
						title={t("accessTokens.secretOnce", { name: created.token.name })}
					>
						<div className="mt-2 flex flex-col gap-2.5">
							<div className="flex items-start gap-2">
								<code className="min-w-0 flex-1 break-all rounded-sm bg-inset px-2 py-1 font-mono text-fg text-xs">
									{created.secret}
								</code>
								<CopyButton
									text={created.secret}
									ariaLabel={t("accessTokens.copySecret")}
								/>
							</div>
							<p className="text-muted text-xs">
								{t("accessTokens.secretHint")}
							</p>
						</div>
					</Callout>
				</div>
			) : (
				<form
					id={formId}
					className="flex flex-col gap-4"
					onSubmit={(e) => {
						e.preventDefault();
						void submit();
					}}
				>
					<p className="text-[13px] text-muted">{t("accessTokens.intro")}</p>
					<FormField label={t("accessTokens.name")}>
						{(p) => (
							<TextInput
								{...p}
								autoFocus
								autoComplete="off"
								spellCheck={false}
								maxLength={NAME_MAX}
								placeholder={t("accessTokens.namePlaceholder")}
								value={name}
								onChange={(e) => setName(e.target.value)}
							/>
						)}
					</FormField>
					<fieldset className="flex flex-col gap-2">
						<legend className="mb-[7px] font-[550] text-[13px] text-fg">
							{t("accessTokens.scopes")}
						</legend>
						{SCOPES.map((s) => (
							// biome-ignore lint/a11y/noLabelWithoutControl: 控件为 Checkbox 组件（内含原生 input）
							<label key={s} className="flex items-start gap-2 text-sm">
								<Checkbox
									className="mt-0.5"
									checked={scopes.has(s)}
									onChange={(e) =>
										setScopes(toggle(scopes, s, e.target.checked))
									}
								/>
								<span className="flex flex-col">
									<span className="text-fg">
										{t(`accessTokens.scope.${SCOPE_KEY[s]}.label`)}
									</span>
									<span className="font-mono text-faint text-xs">{s}</span>
								</span>
							</label>
						))}
					</fieldset>
					<FormField
						label={t("accessTokens.projects.label")}
						aside={t("accessTokens.projects.aside")}
					>
						{(p) => (
							<Select
								{...p}
								value={limitProjects ? "some" : "all"}
								onChange={(v) => setLimitProjects(v === "some")}
								options={[
									{ value: "all", label: t("accessTokens.projects.all") },
									{ value: "some", label: t("accessTokens.projects.some") },
								]}
							/>
						)}
					</FormField>
					{limitProjects && (
						<fieldset className="m-0 flex max-h-48 flex-col gap-1.5 overflow-y-auto p-0">
							<legend className="sr-only">
								{t("accessTokens.projects.pick")}
							</legend>
							{projects.isPending && <Skeleton variant="text" />}
							<LoadError query={projects} />
							{projects.isSuccess && list.length === 0 && (
								<p className="text-faint text-sm">
									{t("accessTokens.projects.none")}
								</p>
							)}
							{list.map((p) => (
								// biome-ignore lint/a11y/noLabelWithoutControl: 控件为 Checkbox 组件（内含原生 input）
								<label key={p.id} className="flex items-center gap-2 text-sm">
									<Checkbox
										checked={projectIds.has(p.id)}
										onChange={(e) =>
											setProjectIds(toggle(projectIds, p.id, e.target.checked))
										}
									/>
									<span className="truncate text-fg">{p.name}</span>
								</label>
							))}
						</fieldset>
					)}
					<FormField label={t("accessTokens.expiry")}>
						{(p) => (
							<Select
								{...p}
								value={days}
								onChange={setDays}
								options={EXPIRY_DAYS.map((d) => ({
									value: d,
									label: t("accessTokens.expiryDays", { count: Number(d) }),
								}))}
							/>
						)}
					</FormField>
					<ErrorText error={op.error} />
				</form>
			)}
		</Dialog>
	);
}

// ---------------------------------------------------------------- 令牌列表

function TokenRow({
	token,
	projectName,
	busy,
	onRevoke,
}: {
	token: AccessToken;
	projectName: (id: string) => string;
	busy: boolean;
	onRevoke: () => void;
}): ReactNode {
	const { t } = useTranslation();
	const day = useFormatDay();
	const status = tokenStatus(token);
	const ids = token.projectIds ?? [];
	return (
		<GroupRow
			icon="lock"
			title={<span className="truncate">{token.name}</span>}
			meta={
				<>
					<code className="font-mono">oat_…{token.hint}</code>
					{SEP}
					<span>
						{SCOPES.filter((s) => token.scopes.includes(s))
							.map((s) => t(`accessTokens.scope.${SCOPE_KEY[s]}.short`))
							.join(" / ")}
					</span>
					{SEP}
					{!token.projectScoped ? (
						<span>{t("accessTokens.projects.all")}</span>
					) : ids.length === 0 ? (
						<span className="text-warn-ink">
							{t("accessTokens.projects.allDeleted")}
						</span>
					) : (
						<span>
							{t("accessTokens.projects.only", {
								names: ids.map(projectName).join(t("accessTokens.listSep")),
							})}
						</span>
					)}
					{SEP}
					<span>
						{t("accessTokens.created", { date: day(token.createdAt) })}
					</span>
					{SEP}
					<span>
						{status === "revoked" && token.revokedAt
							? t("accessTokens.revokedOn", { date: day(token.revokedAt) })
							: t(
									status === "expired"
										? "accessTokens.expiredOn"
										: "accessTokens.expiresOn",
									{ date: day(token.expiresAt) },
								)}
					</span>
					{SEP}
					<span>
						{token.lastUsedAt
							? t("accessTokens.lastUsed", {
									when: formatRelative(token.lastUsedAt),
								})
							: t("accessTokens.neverUsed")}
					</span>
				</>
			}
			trailing={
				<>
					{status === "active" && (
						<Reveal>
							<Button
								size="sm"
								variant="danger"
								pending={busy}
								onClick={onRevoke}
							>
								{t("common.revoke")}
							</Button>
						</Reveal>
					)}
					<StatusCell>
						<StatusText tone={STATUS_TONE[status]}>
							{t(`accessTokens.status.${status}`)}
						</StatusText>
					</StatusCell>
				</>
			}
		/>
	);
}

function TokensGroup({
	ensureVerified,
}: {
	ensureVerified: EnsureVerified;
}): ReactNode {
	const { t } = useTranslation();
	const qc = useQueryClient();
	const tokens = useAccessTokens();
	const projectName = useProjectNames();
	const revoke = useCeremony();
	const [creating, setCreating] = useState(false);
	const list = tokens.data?.tokens ?? [];
	const onRevoke = async (tok: AccessToken) => {
		if (
			!(await confirmAction({
				title: t("accessTokens.revokeConfirm", { name: tok.name }),
				body: t("accessTokens.revokeBody"),
				action: t("common.revoke"),
				danger: true,
			}))
		)
			return;
		await revoke.run(async () => {
			const done = await withReauth(ensureVerified, async () => {
				await unwrap(
					api.DELETE("/api/v1/access-tokens/{id}", {
						params: { path: { id: tok.id } },
					}),
				);
				return true;
			});
			if (done) await qc.invalidateQueries({ queryKey: qk.accessTokens });
		});
	};
	return (
		<Group
			title={t("accessTokens.title")}
			action={
				<Button size="sm" icon="plus" onClick={() => setCreating(true)}>
					{t("accessTokens.new")}
				</Button>
			}
		>
			{tokens.isPending && <Skeleton count={2} />}
			<LoadError query={tokens} />
			{list.length > 0 && (
				<GroupList>
					{list.map((tok) => (
						<TokenRow
							key={tok.id}
							token={tok}
							projectName={projectName}
							busy={revoke.busy}
							onRevoke={() => void onRevoke(tok)}
						/>
					))}
				</GroupList>
			)}
			<ErrorText error={revoke.error} />
			{tokens.isSuccess && (
				<p className="px-1.5 text-faint text-sm">
					{list.length === 0 && (
						<span className="text-muted">
							{t("accessTokens.empty")}
							{" · "}
						</span>
					)}
					{t("accessTokens.hint")}
				</p>
			)}
			{creating && (
				<CreateDialog
					ensureVerified={ensureVerified}
					onClose={() => setCreating(false)}
				/>
			)}
		</Group>
	);
}

// ---------------------------------------------------------------- 审计

function AuditResult({ entry }: { entry: AuditEntry }): ReactNode {
	if (entry.ok) return <span className="tabular-nums">{entry.status}</span>;
	return (
		<span className="flex flex-col text-err tabular-nums">
			<span>{entry.status}</span>
			{entry.code && <span className="font-mono">{entry.code}</span>}
		</span>
	);
}

function AuditGroup(): ReactNode {
	const { t } = useTranslation();
	const tokens = useAccessTokens();
	const projectName = useProjectNames();
	const [token, setToken] = useState("");
	const audit = useAccessTokenAudit(token ? { token } : {});
	const entries = audit.data?.pages.flatMap((p) => p.entries) ?? [];
	const th = "px-1 py-1 font-medium";
	const td = "px-1 py-1.5 align-top";
	return (
		<Group id="access-token-audit" title={t("accessTokens.audit.title")}>
			<GroupPanel>
				<p className="text-xs/normal text-muted">
					{t("accessTokens.audit.intro")}
				</p>
				<Select
					className="w-full max-w-64"
					aria-label={t("accessTokens.audit.tokenFilter")}
					value={token}
					onChange={setToken}
					options={[
						{ value: "", label: t("accessTokens.audit.allTokens") },
						...(tokens.data?.tokens ?? []).map((tok) => ({
							value: tok.id,
							label: `${tok.name} · oat_…${tok.hint}`,
						})),
					]}
				/>
				{audit.isPending && <Skeleton variant="block" />}
				<LoadError query={audit} />
				{audit.isSuccess && entries.length === 0 && (
					<p className="text-faint text-xs">{t("accessTokens.audit.empty")}</p>
				)}
				{entries.length > 0 && (
					<div className="-mx-1 overflow-x-auto">
						<table data-testid="access-token-audit" className="w-full text-xs">
							<thead>
								<tr className="text-left text-faint">
									<th className={th}>{t("accessTokens.audit.col.time")}</th>
									<th className={th}>{t("accessTokens.audit.col.token")}</th>
									<th className={th}>{t("accessTokens.audit.col.action")}</th>
									<th className={th}>{t("accessTokens.audit.col.project")}</th>
									<th className={th}>{t("accessTokens.audit.col.result")}</th>
									<th className={th}>{t("accessTokens.audit.col.ip")}</th>
									<th className={th}>{t("accessTokens.audit.col.detail")}</th>
								</tr>
							</thead>
							<tbody>
								{entries.map((e) => (
									<tr
										key={e.id}
										data-testid="access-token-audit-row"
										className="border-border border-t text-muted"
									>
										<td
											className={`${td} whitespace-nowrap tabular-nums`}
											title={formatDateTime(e.at)}
										>
											{e.threadId ? (
												<Link
													to={`/t/${e.threadId}`}
													className="text-accent hover:underline"
												>
													{formatShortDateTime(e.at)}
												</Link>
											) : (
												formatShortDateTime(e.at)
											)}
										</td>
										<td className={`${td} whitespace-nowrap text-fg`}>
											{e.tokenName}
										</td>
										<td
											className={`${td} whitespace-nowrap ${e.ok ? "" : "text-err"}`}
										>
											{t(`accessTokens.audit.action.${e.action}`)}
										</td>
										<td className={`${td} whitespace-nowrap`}>
											{e.projectId ? projectName(e.projectId) : ""}
										</td>
										<td className={td}>
											<AuditResult entry={e} />
										</td>
										<td className={`${td} whitespace-nowrap font-mono`}>
											{e.ip}
										</td>
										<td className={`${td} max-w-72`}>
											<span
												title={e.detail}
												className="block truncate font-mono text-fg"
											>
												{e.detail}
											</span>
										</td>
									</tr>
								))}
							</tbody>
						</table>
					</div>
				)}
				{audit.hasNextPage && (
					<div>
						<Button
							size="sm"
							variant="ghost"
							busy={audit.isFetchingNextPage}
							onClick={() => void audit.fetchNextPage()}
						>
							{t("accessTokens.audit.more")}
						</Button>
					</div>
				)}
			</GroupPanel>
		</Group>
	);
}

// ---------------------------------------------------------------- 页面

/** App 会话与恢复会话：管理接口只认完整网页会话，引导到浏览器。 */
function BrowserOnly(): ReactNode {
	const { t } = useTranslation();
	return (
		<Group title={t("accessTokens.title")}>
			<GroupList>
				<GroupRow
					icon="lock"
					title={t("accessTokens.browserOnly")}
					meta={t("accessTokens.browserOnlyHint")}
					trailing={
						<a
							href="/settings/access-tokens"
							target="_blank"
							rel="noopener noreferrer"
							className="text-xs/normal text-accent-ink underline underline-offset-3"
						>
							{t("accessTokens.openInBrowser")}
						</a>
					}
				/>
			</GroupList>
		</Group>
	);
}

export default function AccessTokensSettings(): ReactNode {
	const me = useMe();
	const [webauthn] = useState(() => browserSupportsWebAuthn());
	const { ensureVerified, dialog } = useEnsureVerified(webauthn);
	// 没读到当前会话时不能断定「只能在浏览器里管理」
	if (!me.data)
		return me.error ? <LoadError query={me} /> : <Skeleton count={2} />;
	const auth = me.data.auth;
	if (auth.kind !== "web" || auth.deviceId) return <BrowserOnly />;
	return (
		<>
			<TokensGroup ensureVerified={ensureVerified} />
			<AuditGroup />
			{dialog}
		</>
	);
}
