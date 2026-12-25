/**
 * 设置 → 浏览器 Profile 页里的「出口代理」分组（M36）：桌面 Chromium 可以经主人配置的上游代理上网，凭据只存在控制面。
 * 每行 = 名字 · 「带凭据」徽标 · 去掉凭据的 URL · 最近一次测试（出口 IP 与延迟，或错误原因）· 「测试」· ⋯（编辑、删除）。
 * 新增与编辑用 `ProxyEditDialog`，保存后自动测试一次；测试结果按代理 id 从 mutation 缓存里读，不论从哪里发起都显示在对应行上。
 * 删除先经应用内确认；仍被引用（409 `proxy_in_use`）时在行下列出引用方：绑定它的 Profile 与临时覆盖它的 orb（用代表线程标识）。
 */
import type { TFunction } from "i18next";
import { type ReactNode, useState } from "react";
import { useTranslation } from "react-i18next";
import { Link } from "react-router";
import { ApiError, type Schemas } from "../../api/client";
import {
	useBrowserProxies,
	useBrowserProxyTestState,
	useDeleteBrowserProxy,
	useTestBrowserProxy,
} from "../../api/queries";
import { EmptyPanel } from "../../components/settings/agent-config-ui";
import { Badge } from "../../components/ui/data";
import {
	Button,
	ErrorText,
	IconButton,
	Menu,
	Spinner,
} from "../../components/ui/primitives";
import { LoadError, Skeleton } from "../../components/ui/QueryState";
import {
	Group,
	GroupList,
	GroupRow,
	StatusText,
} from "../../components/ui/workbench";
import { confirmAction } from "../../lib/confirm";
import { formatRelative } from "../../lib/format";
import { parseTitleCard } from "../../lib/title";
import { ProxyEditDialog } from "./ProxyEditDialog";

type Proxy = Schemas["BrowserProxy"];

const TEST_ERRORS = [
	"proxy_unreachable",
	"proxy_auth_failed",
	"proxy_refused",
	"ip_echo_failed",
] as const;

/** 测试错误码的文案；不认识的码退回服务端消息（再退回码本身）。 */
export function proxyTestErrorText(
	code: string,
	message: string | undefined,
	t: TFunction,
): string {
	const known = TEST_ERRORS.find((c) => c === code);
	return known
		? t(`browserProfiles.proxy.testError.${known}`)
		: message || code;
}

/** 409 `proxy_in_use` 的错误体；其它错误返回 null。 */
function proxyInUseOf(e: unknown): Schemas["ProxyInUseConflict"] | null {
	if (!(e instanceof ApiError) || e.code !== "proxy_in_use") return null;
	const body = e.body as Partial<Schemas["ProxyInUseConflict"]> | undefined;
	return {
		code: "proxy_in_use",
		message: e.message,
		proxyId: body?.proxyId ?? "",
		profiles: body?.profiles ?? [],
		orbs: body?.orbs ?? [],
	};
}

/** 删除被拒时的引用方清单。 */
function InUseList({
	conflict,
}: {
	conflict: Schemas["ProxyInUseConflict"];
}): ReactNode {
	const { t } = useTranslation();
	return (
		<div role="alert" className="flex flex-col gap-1 text-err text-sm">
			<p>{t("browserProfiles.proxy.inUse")}</p>
			<ul className="flex flex-col gap-0.5 text-xs/normal text-muted">
				{conflict.profiles.map((p) => (
					<li key={p.id}>
						{t("browserProfiles.proxy.usedByProfile", { name: p.name })}
					</li>
				))}
				{conflict.orbs.map((o) => {
					const title = o.threadTitle ? parseTitleCard(o.threadTitle).text : "";
					const label = title
						? t("browserProfiles.proxy.usedByThread", { thread: title })
						: t("browserProfiles.proxy.usedByOrb");
					return (
						<li key={o.id}>
							{o.threadId ? (
								<Link to={`/t/${o.threadId}`} className="hover:underline">
									{label}
								</Link>
							) : (
								label
							)}
						</li>
					);
				})}
			</ul>
		</div>
	);
}

/** 最近一次测试：进行中 / 本次结果（带延迟）/ 服务端记下的上次结果 / 未测试。 */
function TestStatus({ proxy }: { proxy: Proxy }): ReactNode {
	const { t } = useTranslation();
	const run = useBrowserProxyTestState(proxy.id);
	if (run?.status === "pending")
		return (
			<span className="inline-flex items-center gap-1.5 text-xs/normal text-muted">
				<Spinner size={11} />
				{t("browserProfiles.proxy.testing")}
			</span>
		);
	const r = run?.status === "success" ? run.data : undefined;
	if (r)
		return r.ok ? (
			<StatusText tone="ok">
				{t("browserProfiles.proxy.testOk", {
					ip: r.exitIp ?? "?",
					ms: r.latencyMs,
				})}
			</StatusText>
		) : (
			<StatusText tone="err">
				{proxyTestErrorText(r.error?.code ?? "", r.error?.message, t)}
			</StatusText>
		);
	const last = proxy.lastTest;
	if (!last)
		return (
			<span className="text-faint">{t("browserProfiles.proxy.untested")}</span>
		);
	const when = formatRelative(last.at);
	return last.error ? (
		<StatusText tone="err">
			{t("browserProfiles.proxy.lastFailed", {
				reason: proxyTestErrorText(last.error, undefined, t),
				when,
			})}
		</StatusText>
	) : (
		<StatusText tone="ok">
			{t("browserProfiles.proxy.lastOk", { ip: last.exitIp ?? "?", when })}
		</StatusText>
	);
}

function ProxyRow({
	proxy,
	onEdit,
	onTest,
}: {
	proxy: Proxy;
	onEdit: () => void;
	onTest: () => void;
}): ReactNode {
	const { t } = useTranslation();
	const del = useDeleteBrowserProxy();
	const run = useBrowserProxyTestState(proxy.id);
	const inUse = proxyInUseOf(del.error);
	return (
		<GroupRow
			icon="globe"
			title={
				<>
					<span data-testid="browser-proxy-row" className="truncate">
						{proxy.name}
					</span>
					{proxy.hasCredentials && (
						<Badge icon="key">{t("browserProfiles.proxy.withAuth")}</Badge>
					)}
				</>
			}
			meta={
				<>
					<span className="min-w-0 truncate font-mono text-xs">
						{proxy.url}
					</span>
					<TestStatus proxy={proxy} />
				</>
			}
			trailing={
				<>
					<Button
						size="sm"
						disabled={run?.status === "pending"}
						onClick={onTest}
						aria-label={t("browserProfiles.proxy.testNamed", {
							name: proxy.name,
						})}
					>
						{t("browserProfiles.proxy.test")}
					</Button>
					<Menu
						trigger={(p) => (
							<IconButton
								icon="more"
								box="sm"
								label={t("browserProfiles.more", { name: proxy.name })}
								{...p}
							/>
						)}
						items={[
							{
								key: "edit",
								icon: "edit",
								label: t("browserProfiles.proxy.edit"),
								onSelect: onEdit,
							},
							{
								key: "delete",
								icon: "trash",
								label: t("common.delete"),
								danger: true,
								disabled: del.isPending,
								onSelect: async () => {
									if (
										await confirmAction({
											title: t("browserProfiles.proxy.deleteConfirm", {
												name: proxy.name,
											}),
											body: t("browserProfiles.proxy.deleteConfirmBody"),
											action: t("common.delete"),
											danger: true,
										})
									)
										del.mutate(proxy.id);
								},
							},
						]}
					/>
				</>
			}
		>
			{inUse ? (
				<InUseList conflict={inUse} />
			) : run?.status === "error" || del.error ? (
				<div className="flex flex-col gap-1">
					<ErrorText error={run?.status === "error" ? run.error : null} />
					<ErrorText error={del.error} />
				</div>
			) : null}
		</GroupRow>
	);
}

export default function BrowserProxiesGroup(): ReactNode {
	const { t } = useTranslation();
	const proxies = useBrowserProxies();
	const test = useTestBrowserProxy();
	const [editing, setEditing] = useState<string | null>(null);
	const list = proxies.data?.proxies ?? [];
	const edited = list.find((p) => p.id === editing);
	return (
		<Group
			id="browser-proxies"
			title={t("browserProfiles.proxy.title")}
			action={
				<Button size="sm" icon="plus" onClick={() => setEditing("new")}>
					{t("browserProfiles.proxy.add")}
				</Button>
			}
		>
			{proxies.isPending && <Skeleton count={2} />}
			<LoadError query={proxies} />
			{list.length > 0 && (
				<GroupList>
					{list.map((p) => (
						<ProxyRow
							key={p.id}
							proxy={p}
							onEdit={() => setEditing(p.id)}
							onTest={() => test.mutate(p.id)}
						/>
					))}
				</GroupList>
			)}
			{proxies.isSuccess && list.length === 0 && (
				<EmptyPanel>{t("browserProfiles.proxy.emptyTitle")}</EmptyPanel>
			)}
			{proxies.isSuccess && (
				<p className="px-1.5 text-faint text-sm">
					{t("browserProfiles.proxy.hint")}
				</p>
			)}
			{(editing === "new" || edited) && (
				<ProxyEditDialog
					key={editing}
					proxy={edited}
					onClose={() => setEditing(null)}
					// 保存后自动测试一次，结果显示在该行
					onSaved={(p) => test.mutate(p.id)}
				/>
			)}
		</Group>
	);
}
