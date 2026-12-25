/**
 * 设置导航：搜索 + 六组分区，每组一个颜色。宽屏是侧栏里的目录（`rail`；侧栏收起时在设置页左边），
 * 手机是 `/settings` 的分组首页（`index`，D 分组列表），行尾带几页的当前值。
 * 搜索按分区名与该分区的关键词（`settings.keywords.<id>`，列出页内各项设置的叫法）匹配，不区分大小写；
 * 同时按设置行索引（lib/settings-index）匹配到页内的具体一行，列在所属分区下面，点了跳到那一行。
 */
import {
	type ComponentType,
	Fragment,
	type ReactNode,
	useMemo,
	useState,
} from "react";
import { useTranslation } from "react-i18next";
import { Link, NavLink } from "react-router";
import { useGitHubStatus } from "../../api/github-queries";
import { useNotificationChannels } from "../../api/notify-queries";
import { useBrowserProfiles } from "../../api/queries";
import { Icon } from "../../components/ui/icons";
import { TextInput } from "../../components/ui/primitives";
import { EmptyLine } from "../../components/ui/QueryState";
import { Group, GroupList } from "../../components/ui/workbench";
import { host } from "../../lib/host";
import {
	SETTINGS_ROWS,
	type SettingsRow,
	settingsRowPath,
} from "../../lib/settings-index";
import { useTheme } from "../../state/theme";
import {
	SETTINGS_GROUPS,
	type SettingsEntry,
	type SettingsSection,
	visibleEntries,
} from "./registry";
import { HueTile } from "./SettingsHead";

/** 手机目录行尾的当前值：不用点进去就能看到的几项，没取到就空着。 */
const VALUES: Partial<Record<SettingsSection, ComponentType>> = {
	appearance: function Accent() {
		const { t } = useTranslation();
		return t(`appearance.accents.${useTheme((s) => s.accent)}`);
	},
	notifications: function Channels() {
		const { t } = useTranslation();
		const count = useNotificationChannels().data?.channels.length;
		return count ? t("settings.values.channels", { count }) : null;
	},
	git: function Account() {
		const login = useGitHubStatus().data?.identities.user?.login;
		return login ? `@${login}` : null;
	},
	"web-logins": function Profiles() {
		const { t } = useTranslation();
		const count = useBrowserProfiles().data?.profiles.length;
		return count ? t("settings.values.profiles", { count }) : null;
	},
};

function RowValue({ id }: { id: SettingsSection }): ReactNode {
	const Value = VALUES[id];
	return Value && <Value />;
}

interface Match {
	entry: SettingsEntry;
	/** 命中的设置行；没有搜索词时为空 */
	rows: readonly SettingsRow[];
}

/** 按搜索词过滤可见分区与其中的设置行；空词返回全部分区。 */
function useFiltered(query: string): readonly Match[] {
	const { t } = useTranslation();
	return useMemo(() => {
		const all = visibleEntries(host.desktop !== null);
		const q = query.trim().toLocaleLowerCase();
		if (!q) return all.map((entry) => ({ entry, rows: [] }));
		const hit = (text: string) => text.toLocaleLowerCase().includes(q);
		return all
			.map((entry) => ({
				entry,
				rows: SETTINGS_ROWS.filter(
					(r) => r.page === entry.id && hit(`${t(r.labelKey)} ${r.keywords}`),
				),
			}))
			.filter(
				({ entry: { id }, rows }) =>
					rows.length > 0 ||
					hit(`${t(`settings.${id}`)} ${t(`settings.keywords.${id}`)} ${id}`),
			);
	}, [query, t]);
}

export function SettingsNav({
	variant,
}: {
	variant: "rail" | "index";
}): ReactNode {
	const { t } = useTranslation();
	const [query, setQuery] = useState("");
	const matches = useFiltered(query);
	const groups = SETTINGS_GROUPS.map((g) => ({
		g,
		items: matches.filter((m) => m.entry.group === g),
	})).filter((x) => x.items.length > 0);
	return (
		<nav
			aria-label={t("nav.settings")}
			className={`flex flex-col ${variant === "rail" ? "gap-4" : "gap-[30px]"}`}
		>
			<TextInput
				type="search"
				value={query}
				aria-label={t("settings.search")}
				placeholder={t("settings.search")}
				onChange={(e) => setQuery(e.target.value)}
				onKeyDown={(e) => {
					if (e.key === "Escape" && query) {
						e.stopPropagation();
						setQuery("");
					}
				}}
			/>
			{groups.length === 0 && (
				<div className="px-1.5">
					<EmptyLine>{t("settings.noMatch")}</EmptyLine>
				</div>
			)}
			{groups.map(({ g, items }) =>
				variant === "rail" ? (
					<section key={g} className="flex flex-col gap-0.5">
						<h2 className="px-2 pb-1 font-semibold text-xs/normal text-muted">
							{t(`settings.groups.${g}`)}
						</h2>
						{items.map(({ entry: e, rows }) => (
							<Fragment key={e.id}>
								<NavLink
									to={`/settings/${e.id}`}
									data-settings-entry={e.id}
									className={({ isActive }) =>
										`settings-nav-row flex h-[34px] items-center gap-2.5 rounded-md px-2 text-fg text-sm/normal transition-colors duration-150 ${isActive ? "font-semibold" : "hover:bg-[var(--sb-hover)]"}`
									}
								>
									<HueTile icon={e.icon} hue={e.hue} size="sm" />
									<span className="min-w-0 flex-1 truncate">
										{t(`settings.${e.id}`)}
									</span>
								</NavLink>
								{rows.map((r) => (
									<Link
										key={r.id}
										to={settingsRowPath(r)}
										data-settings-hit-link={r.id}
										className="flex min-h-7 items-center rounded-[9px] py-1 pr-2 pl-10 text-muted text-xs transition-colors duration-150 hover:bg-[var(--sb-hover)] hover:text-fg"
									>
										<span className="min-w-0 truncate">{t(r.labelKey)}</span>
									</Link>
								))}
							</Fragment>
						))}
					</section>
				) : (
					<Group
						key={g}
						title={t(`settings.groups.${g}`)}
						meta={g === "agent" && t("settings.groupHint.agent")}
					>
						<GroupList>
							{items.map(({ entry: e, rows }) => (
								<li key={e.id}>
									<NavLink
										to={`/settings/${e.id}`}
										data-settings-entry={e.id}
										className="flex min-h-12 items-center gap-3 py-2 pr-3 pl-3.5 transition-colors duration-150 hover:bg-raised"
									>
										<HueTile icon={e.icon} hue={e.hue} size="md" />
										<span className="min-w-0 flex-1 truncate font-[550] text-base text-fg">
											{t(`settings.${e.id}`)}
										</span>
										{VALUES[e.id] && (
											<span className="max-w-[45%] truncate text-muted text-sm">
												<RowValue id={e.id} />
											</span>
										)}
										<Icon
											name="chevronRight"
											size={14}
											className="shrink-0 text-faint"
										/>
									</NavLink>
									{rows.map((r) => (
										<Link
											key={r.id}
											to={settingsRowPath(r)}
											data-settings-hit-link={r.id}
											className="flex min-h-11 items-center py-2 pr-3 pl-14 text-muted text-sm transition-colors duration-150 hover:bg-raised hover:text-fg"
										>
											<span className="min-w-0 truncate">{t(r.labelKey)}</span>
										</Link>
									))}
								</li>
							))}
						</GroupList>
					</Group>
				),
			)}
		</nav>
	);
}
