/**
 * 设置 → 浏览器 Profile（M8 4.6、M36）：分组右上「新建」打开 `ProfileCreateDialog`（名字 + 头像色）；
 * 每行 = 头像 · 名字 · 绑定的出口代理 · 「Agent 可选」徽标 · 状态（空闲 / 使用中 · 线程（链接）/ 只读副本数 / 上次保存失败的原因）、
 * 已登录站点数（近似）、大小、上次保存时间 · 「管理」（`ProfileManageDialog`：改名、头像色、出口代理、Agent 选用、删除）。
 * 同页下方是出口代理分组（`BrowserProxiesGroup`）。
 */
import { type ReactNode, useState } from "react";
import { useTranslation } from "react-i18next";
import { Link } from "react-router";
import type { Schemas } from "../../api/client";
import { useBrowserProfiles } from "../../api/queries";
import { ProfileAvatar } from "../../components/desktop/ProfileAvatar";
import { ProfileCreateDialog } from "../../components/desktop/ProfileCreateDialog";
import { ProfileManageDialog } from "../../components/desktop/ProfileManageDialog";
import { holderTitle } from "../../components/desktop/profile-status";
import { EmptyPanel } from "../../components/settings/agent-config-ui";
import { Badge } from "../../components/ui/data";
import { Button } from "../../components/ui/primitives";
import { LoadError, Skeleton } from "../../components/ui/QueryState";
import { Group, GroupList, GroupRow } from "../../components/ui/workbench";
import { formatBytes, formatRelative } from "../../lib/format";
import BrowserProxiesGroup from "./BrowserProxiesGroup";

type Profile = Schemas["BrowserProfile"];

function ProfileRow({
	profile,
	onManage,
}: {
	profile: Profile;
	onManage: () => void;
}): ReactNode {
	const { t } = useTranslation();
	const holder = profile.holder;
	const readers = profile.readers?.length ?? 0;
	const sites = profile.siteCount;
	const inUse = holder && (
		<Badge tone="frost" icon="lock">
			{t("browserProfiles.inUse", { thread: holderTitle(holder, t) })}
		</Badge>
	);
	return (
		<GroupRow
			leading={<ProfileAvatar profile={profile} size={28} />}
			title={
				<>
					<span data-testid="browser-profile-row" className="truncate">
						{profile.name}
					</span>
					{profile.proxyId && (
						<Badge icon="globe" title={t("browserProfiles.proxyBinding")}>
							{profile.proxyName ?? t("deskPanel.egress.missing")}
						</Badge>
					)}
					{profile.agentSelectable && (
						<Badge
							icon="robot"
							title={t("browserProfiles.agentSelectableHint")}
						>
							{t("browserProfiles.agentBadge")}
						</Badge>
					)}
				</>
			}
			meta={
				<>
					{holder?.threadId ? (
						// 链接包在徽章外：徽章里的文字截断会把链接的焦点环一起切掉
						<Link
							to={`/t/${holder.threadId}`}
							className="inline-flex min-w-0 max-w-full rounded hover:[&_span]:underline"
						>
							{inUse}
						</Link>
					) : holder ? (
						inUse
					) : (
						<span>{t("browserProfiles.idle")}</span>
					)}
					{readers > 0 && (
						<Badge icon="eye">
							{t("browserProfiles.readers", { count: readers })}
						</Badge>
					)}
					{sites !== undefined && (
						<span
							className="tabular-nums"
							title={t("deskPanel.card.sitesHint")}
						>
							{sites === 0
								? t("deskPanel.card.noSites")
								: t("deskPanel.card.sites", { count: sites })}
						</span>
					)}
					<span className="tabular-nums">
						{profile.revision > 0
							? formatBytes(profile.sizeBytes)
							: t("browserProfiles.empty")}
					</span>
					<span>
						{profile.savedAt
							? t("browserProfiles.savedAt", {
									when: formatRelative(profile.savedAt),
								})
							: t("browserProfiles.neverSaved")}
					</span>
				</>
			}
			trailing={
				<Button
					size="sm"
					onClick={onManage}
					aria-label={t("browserProfiles.manageNamed", { name: profile.name })}
				>
					{t("browserProfiles.manage")}
				</Button>
			}
		>
			{profile.saveError && (
				<p className="text-xs/normal text-warn-ink">
					{t("browserProfiles.saveFailed", {
						reason: t(`browserProfiles.saveError.${profile.saveError}`),
					})}
				</p>
			)}
		</GroupRow>
	);
}

export default function BrowserProfilesSettings(): ReactNode {
	const { t } = useTranslation();
	const profiles = useBrowserProfiles();
	const [creating, setCreating] = useState(false);
	// 记 id 而不是对象：列表刷新后弹层拿到的是最新的 Profile
	const [managing, setManaging] = useState<string | null>(null);
	const list = profiles.data?.profiles ?? [];
	const managed = list.find((p) => p.id === managing);
	return (
		<>
			<Group
				title={t("browserProfiles.title")}
				action={
					<Button size="sm" icon="plus" onClick={() => setCreating(true)}>
						{t("browserProfiles.add")}
					</Button>
				}
			>
				{profiles.isPending && <Skeleton count={2} />}
				<LoadError query={profiles} />
				{list.length > 0 && (
					<GroupList>
						{list.map((p) => (
							<ProfileRow
								key={p.id}
								profile={p}
								onManage={() => setManaging(p.id)}
							/>
						))}
					</GroupList>
				)}
				{profiles.isSuccess && list.length === 0 && (
					<EmptyPanel>{t("browserProfiles.emptyTitle")}</EmptyPanel>
				)}
				{profiles.isSuccess && (
					<p className="px-1.5 text-faint text-sm">
						{t("browserProfiles.emptyHint")}
					</p>
				)}
				{creating && <ProfileCreateDialog onClose={() => setCreating(false)} />}
				{managed && (
					<ProfileManageDialog
						key={managed.id}
						profile={managed}
						onClose={() => setManaging(null)}
					/>
				)}
			</Group>
			<BrowserProxiesGroup />
		</>
	);
}
