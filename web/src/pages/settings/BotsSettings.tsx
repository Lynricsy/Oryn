/**
 * 设置 → Bots（M44，「助手与 Agent」组）：主 Bot（即全局助手）与专职 Bot。
 * - 列表（`/settings/bots`）：未归档的 Bot（主 Bot 在前、标「主」），名字、头衔，行尾是详情与归档；已归档的折叠在下面，展开可取消归档。
 *   「新建 Bot」打开对话框（名字必填，头衔、工作内容、persona、头像可选），建好后直接进它的主线（M49，那里是第一次对话的空状态）；
 *   未归档的专职 Bot 超过 20 个时服务端照样新建，响应里的 `warning` 用轻提示显示。
 *   归档前先确认，说明后果（主线归档、定时暂停；取消归档恢复）；主 Bot 不能归档。
 * - 详情（`/settings/bots/<id>`）：身份（`BotIdentityCard`，`PUT bots/{id}/identity`）、技能（`BotSkillsCard`）、
 *   主线备忘（`PUT bots/{id}/notes`，上限 {@link NOTES_LIMIT} 字）、电脑（`BotComputerCard`：绑定共享 / 自己的 / 不用，
 *   `PUT bots/{id}/computer/binding`，改成「自己的电脑」先确认——没有时会新建一台；下面是电脑的状态与改绑附注 `note`；
 *   用电脑时再给它的屏借用一个浏览器 Profile（M45，`PUT | DELETE bots/{id}/computer/profile`，独占或只读））与归档状态。
 * 按 settings-ia「一个设置只有一个家」：Bot 的身份、技能与备忘只在这里编辑，「全局助手」页只放指向主 Bot 详情的入口（`BotsEntryCard`）。
 * M47：列表页头与「新建 Bot」对话框里有「从模板创建」与「导入」，进 `/settings/bots/import`（`BotImport.tsx`）；
 *   详情里有「导出」（`BotExportCard`，下载 `<名字>.oryn-bot.json`）。
 * M48：电脑卡之后是「能碰到什么」（`BotReachCard`，只读）。
 * M49：备忘卡带「历史」（`NotesHistory`，被覆盖前的旧版可恢复），之后是工作日志（`BotJournalCard`，专职 Bot 的私有日志；
 *   主 Bot 一行说明）；电脑卡之后紧跟巡视（`BotPatrolCard`）。
 * M54：巡视之后是每日回顾（`BotRecapCard`，开关、时间、哪几天、时区、现在回顾一次与最近的运行）。
 * 每日回顾之后是顾问（`BotAdvisorCard`：按 Bot 开关 omp advisor，默认跟随全局 config.yml）。
 */
import { useQueryClient } from "@tanstack/react-query";
import { type ReactNode, useState } from "react";
import { useTranslation } from "react-i18next";
import { Link, useMatch, useNavigate, useParams } from "react-router";
import {
	type Bot,
	type BotComputer,
	type BotComputerProfileChoice,
	bindingChoice,
	type ComputerBindingChoice,
	NOTES_LIMIT,
	useBot,
	useBotComputer,
	useBotComputerProfile,
	useBotNotes,
	useBots,
	useCreateBot,
	usePutBotComputerBinding,
	usePutBotNotes,
	useSetBotArchived,
} from "../../api/bot-queries";
import type { Schemas } from "../../api/client";
import { saveBotIdentity } from "../../api/identity-queries";
import { useBrowserProfiles, useLiveOrbs } from "../../api/queries";
import { useBotName } from "../../components/assistant/bot-name";
import { NotesHistory } from "../../components/assistant/NotesHistory";
import {
	holderTitle,
	type ProfileConflict,
	profileConflictOf,
} from "../../components/desktop/profile-status";
import { AvatarEditor } from "../../components/settings/AvatarEditor";
import { GroupNote } from "../../components/settings/agent-config-ui";
import { useAsync } from "../../components/settings/useAsync";
import { Badge, Callout } from "../../components/ui/data";
import { AssistantAvatar } from "../../components/ui/IdentityAvatar";
import { Icon } from "../../components/ui/icons";
import { OrbBead } from "../../components/ui/OrbBead";
import {
	Button,
	Dialog,
	describeError,
	ErrorText,
	IconButton,
	Radio,
	Select,
	Spinner,
	TextArea,
	TextInput,
} from "../../components/ui/primitives";
import {
	LoadError,
	QueryState,
	Skeleton,
} from "../../components/ui/QueryState";
import {
	FormField,
	Group,
	GroupList,
	GroupPanel,
	GroupRow,
} from "../../components/ui/workbench";
import { runeCount } from "../../lib/artifacts/editable";
import {
	botComputerPath,
	botPath,
	botSettingsPath,
	PRIMARY_BOT_ID,
} from "../../lib/bots";
import { confirmAction } from "../../lib/confirm";
import { clearSent, useDialogDraft } from "../../lib/dialog-draft";
import { formatRelative } from "../../lib/format";
import { leaveNow, useUnsaved } from "../../lib/leave-page";
import { useDropSavedDraft } from "../../state/kept-drafts";
import { showToast } from "../../state/toasts";
import { BotAdvisorCard } from "./BotAdvisorCard";
import { BotExportCard } from "./BotExportCard";
import { BotImportPage } from "./BotImport";
import { BotJournalCard } from "./BotJournalCard";
import { BotPatrolCard } from "./BotPatrolCard";
import { BotReachCard } from "./BotReachCard";
import { BotRecapCard } from "./BotRecapCard";
import { BotSkillsCard } from "./BotSkillsCard";
import { BotIdentityCard, PERSONA_LIMIT } from "./IdentitySettings";

/** 行尾的「打开」：链接，外观同幽灵小按钮。 */
export const LINK_BUTTON =
	"inline-flex h-7 select-none items-center justify-center gap-1 whitespace-nowrap rounded-[10px] px-2.5 font-medium text-muted text-xs transition-colors duration-150 hover:bg-hover hover:text-fg";

/** 归档 / 取消归档：随时能恢复，直接做；归档后给一个撤销。失败显示在各页的错误行。 */
function useArchiveToggle() {
	const { t } = useTranslation();
	const set = useSetBotArchived();
	const toggle = async (bot: Bot, name: string): Promise<void> => {
		const archived = !bot.archivedAt;
		await set.mutateAsync({ id: bot.id, archived });
		if (!archived) return;
		showToast({
			text: t("bots.archivedToast", { name }),
			action: {
				label: t("bots.undo"),
				// 点撤销时可能已经离开这一页，失败要自己说
				run: () =>
					void set
						.mutateAsync({ id: bot.id, archived: false })
						.catch((e: unknown) =>
							showToast({ tone: "err", text: describeError(e, t) }),
						),
			},
		});
	};
	return { toggle, pending: set.isPending, error: set.error };
}

/** 列表里的一行：头像、名字（主 Bot 标「主」）、头衔；行尾是归档（专职 Bot）与详情。 */
function BotRow({
	bot,
	onToggleArchive,
	busy,
}: {
	bot: Bot;
	onToggleArchive: (bot: Bot, name: string) => void;
	busy: boolean;
}): ReactNode {
	const { t } = useTranslation();
	const name = useBotName(bot.id);
	const archived = Boolean(bot.archivedAt);
	return (
		<GroupRow
			leading={<AssistantAvatar botId={bot.id} size={28} shape="circle" />}
			title={
				<>
					<span data-bot-row={bot.id} className="truncate">
						{name}
					</span>
					{bot.isPrimary && <Badge>{t("bots.primary")}</Badge>}
				</>
			}
			meta={
				archived && bot.archivedAt ? (
					<span>
						{t("bots.archivedAt", { when: formatRelative(bot.archivedAt) })}
					</span>
				) : bot.title ? (
					<span className="truncate">{bot.title}</span>
				) : undefined
			}
			trailing={
				<>
					{archived ? (
						<Button
							size="sm"
							variant="ghost"
							pending={busy}
							onClick={() => onToggleArchive(bot, name)}
						>
							{t("bots.unarchive")}
						</Button>
					) : (
						!bot.isPrimary && (
							<IconButton
								icon="archive"
								box="sm"
								label={t("bots.archiveNamed", { name })}
								pending={busy}
								onClick={() => onToggleArchive(bot, name)}
							/>
						)
					)}
					<Link
						to={botSettingsPath(bot.id)}
						aria-label={t("bots.openNamed", { name })}
						className={LINK_BUTTON}
					>
						{t("bots.open")}
						<Icon name="chevronRight" size={13} aria-hidden />
					</Link>
				</>
			}
		/>
	);
}

/**
 * 新建专职 Bot：名字必填；头衔、工作内容、persona、头像可选。成功后关闭并进它的主线；响应带 `warning` 时用轻提示显示。
 * 建好时表单又改过就留在这里（关闭规则见 `lib/dialog-draft.ts`），再保存改的是刚建的这个 Bot 的身份。
 */
function CreateBotDialog({ onClose }: { onClose: () => void }): ReactNode {
	const { t } = useTranslation();
	const navigate = useNavigate();
	const qc = useQueryClient();
	const create = useCreateBot();
	const update = useAsync();
	const [name, setName] = useState("");
	const [title, setTitle] = useState("");
	const [duties, setDuties] = useState("");
	const [persona, setPersona] = useState("");
	const [avatar, setAvatar] = useState<Schemas["AvatarIdentity"]>({});
	const draft = { name, title, duties, persona, avatar };
	const [saved, setSaved] = useState(draft);
	const { dirty, leave, settle } = useDialogDraft(draft, saved, onClose);
	const [created, setCreated] = useState<string | null>(null);
	const busy = create.isPending || update.busy;
	const dutiesTooLong =
		duties.length > PERSONA_LIMIT && runeCount(duties) > PERSONA_LIMIT;
	const personaTooLong =
		persona.length > PERSONA_LIMIT && runeCount(persona) > PERSONA_LIMIT;
	const ready =
		name.trim() !== "" && !dutiesTooLong && !personaTooLong && !busy;
	const submit = () => {
		if (!ready) return;
		const body: Schemas["BotCreate"] = { name: name.trim() };
		const text = { title, duties, persona };
		for (const key of ["title", "duties", "persona"] as const) {
			const value = text[key].trim();
			if (value) body[key] = value;
		}
		if (avatar.avatarImage) body.avatarImage = avatar.avatarImage;
		else if (avatar.avatarIcon) body.avatarIcon = avatar.avatarIcon;
		const finish = (botId: string) => {
			const closed = settle(draft, () => {
				onClose();
				// 表单里的都已存下
				leaveNow(() => navigate(botPath(botId)));
			});
			if (closed) return;
			setSaved(draft);
			setCreated(botId);
		};
		if (created) {
			void update
				.run(() => saveBotIdentity(qc, created, body))
				.then((ok) => ok && finish(created));
			return;
		}
		create.mutate(body, {
			onSuccess: (res) => {
				if (res.warning) showToast({ text: res.warning });
				finish(res.bot.id);
			},
		});
	};
	return (
		<Dialog
			open
			wide
			unsaved={dirty || busy}
			onClose={leave}
			title={t("bots.createTitle")}
			footer={
				<>
					<Button variant="ghost" onClick={leave}>
						{t("common.cancel")}
					</Button>
					<Button
						variant="primary"
						busy={busy}
						disabled={!ready}
						onClick={submit}
					>
						{created ? t("common.save") : t("bots.create")}
					</Button>
				</>
			}
		>
			<form
				data-testid="bot-create"
				className="flex flex-col gap-4"
				onSubmit={(e) => {
					e.preventDefault();
					submit();
				}}
			>
				<p className="text-muted text-xs">{t("bots.createHint")}</p>
				<p data-testid="bot-create-alt" className="text-muted text-xs">
					{t("botImport.createAlt")}{" "}
					<Link
						to="/settings/bots/import?from=templates"
						className="text-accent-ink underline-offset-2 hover:underline"
					>
						{t("botImport.fromTemplate")}
					</Link>
					{" · "}
					<Link
						to="/settings/bots/import"
						className="text-accent-ink underline-offset-2 hover:underline"
					>
						{t("botImport.import")}
					</Link>
				</p>
				<FormField label={t("identity.name")}>
					{(p) => (
						<TextInput
							{...p}
							required
							maxLength={40}
							className="max-w-72"
							placeholder={t("bots.namePlaceholder")}
							value={name}
							onChange={(e) => setName(e.target.value)}
						/>
					)}
				</FormField>
				<FormField label={t("identity.title")} optional={t("bots.optional")}>
					{(p) => (
						<TextInput
							{...p}
							maxLength={80}
							className="max-w-md"
							placeholder={t("identity.titlePlaceholder")}
							value={title}
							onChange={(e) => setTitle(e.target.value)}
						/>
					)}
				</FormField>
				<FormField
					label={t("identity.duties")}
					optional={t("bots.optional")}
					aside={
						dutiesTooLong
							? t("identity.personaTooLong", { limit: PERSONA_LIMIT })
							: undefined
					}
				>
					{(p) => (
						<TextArea
							{...p}
							mono={false}
							rows={5}
							aria-invalid={dutiesTooLong || undefined}
							placeholder={t("bots.dutiesPlaceholder")}
							value={duties}
							onChange={(e) => setDuties(e.target.value)}
						/>
					)}
				</FormField>
				<FormField
					label={t("identity.persona")}
					optional={t("bots.optional")}
					aside={
						personaTooLong
							? t("identity.personaTooLong", { limit: PERSONA_LIMIT })
							: undefined
					}
				>
					{(p) => (
						<TextArea
							{...p}
							mono={false}
							rows={5}
							aria-invalid={personaTooLong || undefined}
							placeholder={t("bots.personaPlaceholder")}
							value={persona}
							onChange={(e) => setPersona(e.target.value)}
						/>
					)}
				</FormField>
				<AvatarEditor
					value={avatar}
					busy={busy}
					resetLabel={t("appearance.avatarReset")}
					onChange={(next) => {
						setAvatar(next);
						return Promise.resolve(true);
					}}
				/>
				<ErrorText error={create.error ?? update.error} />
			</form>
		</Dialog>
	);
}

/** `/settings/bots`：Bot 列表、新建与归档。 */
function BotList(): ReactNode {
	const { t } = useTranslation();
	const navigate = useNavigate();
	const q = useBots(true);
	const archive = useArchiveToggle();
	const [creating, setCreating] = useState(false);
	const [showArchived, setShowArchived] = useState(false);
	const bots = q.data?.bots ?? [];
	const active = bots.filter((b) => !b.archivedAt);
	const archived = bots.filter((b) => b.archivedAt);
	const toggle = (bot: Bot, name: string) =>
		void archive.toggle(bot, name).catch(() => undefined);
	return (
		<>
			<Group
				title={t("bots.listTitle")}
				action={
					<>
						<Button
							size="sm"
							variant="ghost"
							icon="sparkle"
							onClick={() => navigate("/settings/bots/import?from=templates")}
						>
							{t("botImport.fromTemplate")}
						</Button>
						<Button
							size="sm"
							variant="ghost"
							icon="upload"
							onClick={() => navigate("/settings/bots/import")}
						>
							{t("botImport.import")}
						</Button>
						<Button size="sm" icon="plus" onClick={() => setCreating(true)}>
							{t("bots.new")}
						</Button>
					</>
				}
			>
				<div data-testid="bot-list" className="contents">
					<QueryState query={q}>
						{() => (
							<GroupList>
								{active.map((b) => (
									<BotRow
										key={b.id}
										bot={b}
										busy={archive.pending}
										onToggleArchive={toggle}
									/>
								))}
							</GroupList>
						)}
					</QueryState>
				</div>
				<ErrorText error={archive.error} />
				<GroupNote>{t("bots.hint")}</GroupNote>
			</Group>
			{archived.length > 0 && (
				<Group
					title={t("bots.archivedTitle", { n: archived.length })}
					action={
						<Button
							size="sm"
							variant="ghost"
							aria-expanded={showArchived}
							onClick={() => setShowArchived((v) => !v)}
						>
							{showArchived ? t("bots.hideArchived") : t("bots.showArchived")}
						</Button>
					}
				>
					{showArchived && (
						<div data-testid="bot-archived" className="contents">
							<GroupList>
								{archived.map((b) => (
									<BotRow
										key={b.id}
										bot={b}
										busy={archive.pending}
										onToggleArchive={toggle}
									/>
								))}
							</GroupList>
						</div>
					)}
				</Group>
			)}
			{creating && <CreateBotDialog onClose={() => setCreating(false)} />}
		</>
	);
}

/** 某个 Bot 的主线备忘：整段改写，带字数（上限同服务端）；超长时提示压缩、不能保存。 */
function BotNotesCard({ botId }: { botId: string }): ReactNode {
	const { t } = useTranslation();
	const notes = useBotNotes(botId);
	const put = usePutBotNotes(botId);
	// null = 还没改动，显示服务端的版本
	const [draft, setDraft] = useState<string | null>(null);
	const saved = notes.data?.text ?? "";
	const text = draft ?? saved;
	const count = [...text].length;
	const over = count > NOTES_LIMIT;
	const dirty = draft !== null && draft !== saved;
	useUnsaved(dirty);
	useDropSavedDraft(draft, notes.data?.text, setDraft);
	return (
		<Group
			title={t("mainline.notes.title")}
			action={
				<>
					{(notes.isFetching || put.isPending) && <Spinner />}
					<NotesHistory
						botId={botId}
						draft={dirty ? draft : null}
						onDraft={setDraft}
					/>
				</>
			}
		>
			<GroupPanel>
				<div data-testid="bot-notes" className="flex flex-col gap-2">
					<p className="text-xs text-muted leading-normal">
						{t("mainline.notes.hint")}
					</p>
					<LoadError query={notes} />
					{notes.isPending ? (
						<Skeleton variant="block" height={140} />
					) : notes.isLoadingError ? null : (
						<TextArea
							mono={false}
							rows={6}
							aria-label={t("mainline.notes.title")}
							aria-invalid={over || undefined}
							data-draft-kept=""
							value={text}
							onChange={(e) => setDraft(e.target.value)}
						/>
					)}
					<div className="flex flex-wrap items-center justify-between gap-3 text-xs">
						<span role={over ? "alert" : undefined} className="text-err">
							{over ? t("mainline.notes.tooLong", { limit: NOTES_LIMIT }) : ""}
						</span>
						<span className="ml-auto flex shrink-0 items-center gap-2">
							{notes.data && (
								<span
									className={`tabular-nums ${over ? "text-err" : "text-faint"}`}
								>
									{count} / {NOTES_LIMIT}
								</span>
							)}
							<Button
								size="sm"
								variant="primary"
								busy={put.isPending}
								disabled={!dirty || over || !notes.data}
								onClick={() =>
									put.mutate(text, {
										onSuccess: () =>
											setDraft(clearSent<string | null>(text, null)),
									})
								}
							>
								{t("common.save")}
							</Button>
						</span>
					</div>
					<ErrorText error={put.error} />
				</div>
			</GroupPanel>
		</Group>
	);
}

const COMPUTER_CHOICES: readonly ComputerBindingChoice[] = [
	"shared",
	"own",
	"none",
];

/**
 * 某个 Bot 的电脑：三选一的绑定（选中即保存；改成「自己的电脑」先确认），下面一行是电脑的状态（链到电脑页），
 * 改绑的附注（原来的独立电脑没删）显示在下面。
 */
function BotComputerCard({ botId }: { botId: string }): ReactNode {
	const { t } = useTranslation();
	const name = useBotName(botId);
	const computer = useBotComputer(botId);
	const put = usePutBotComputerBinding(botId);
	const orbs = useLiveOrbs();
	const data = computer.data;
	const current = data?.binding ? bindingChoice(data.binding) : undefined;
	// 保存中先显示所选的那项
	const shown = put.isPending ? put.variables : current;
	const orb = data?.orbId ? orbs.find((o) => o.id === data.orbId) : undefined;
	const state = orb?.state ?? data?.state;
	const choose = async (c: ComputerBindingChoice) => {
		if (c === current) return;
		if (
			c === "own" &&
			!(await confirmAction({
				title: t("botComputer.ownConfirm", { name }),
				body: t("botComputer.ownConfirmBody"),
				action: t("botComputer.ownConfirmAction"),
			}))
		)
			return;
		put.mutate(c);
	};
	let status: { title: ReactNode; meta: ReactNode } | null = null;
	if (data && current === "none")
		status = {
			title: t("botComputer.status.none"),
			meta: t("botComputer.status.noneHint"),
		};
	else if (data && !data.orbId)
		status =
			current === "own"
				? {
						title: (
							<span className="text-warn">{t("botComputer.status.gone")}</span>
						),
						meta: t("botComputer.status.goneHint"),
					}
				: {
						title: t("botComputer.status.notYet"),
						meta: t("botComputer.status.notYetHint"),
					};
	else if (data)
		status = {
			title: (
				<span className="inline-flex items-center gap-1.5">
					{state && <OrbBead state={state} size={10} />}
					{state ? t(`orbState.${state}`) : "—"}
				</span>
			),
			meta: (
				<>
					{data.providerName && <span>{data.providerName}</span>}
					{data.type && <span>· {data.type}</span>}
					{current === "shared" && (
						<span>· {t("botComputer.status.sharedWith")}</span>
					)}
				</>
			),
		};
	return (
		<Group
			title={t("botComputer.title")}
			action={(computer.isFetching || put.isPending) && <Spinner />}
		>
			<LoadError query={computer} />
			{computer.isPending ? (
				<Skeleton count={4} />
			) : (
				<fieldset
					disabled={put.isPending || !data}
					className="contents"
					aria-label={t("botComputer.title")}
				>
					<ul
						data-testid="bot-computer"
						className="glass-static divide-y divide-border overflow-hidden rounded-lg"
					>
						{COMPUTER_CHOICES.map((c) => (
							<li key={c}>
								{/* biome-ignore lint/a11y/noLabelWithoutControl: 控件为 Radio 组件（内含原生 input） */}
								<label
									data-computer-choice={c}
									className="flex min-h-14 cursor-pointer items-start gap-3 py-3 pr-3 pl-3.5 transition-colors duration-150 hover:bg-raised"
								>
									<Radio
										name={`bot-computer-${botId}`}
										className="mt-0.5"
										checked={shown === c}
										onChange={() => void choose(c)}
									/>
									<span className="flex min-w-0 flex-1 flex-col gap-0.5">
										<span className="font-[550] text-fg text-sm">
											{t(`botComputer.choice.${c}`)}
										</span>
										<span className="text-xs text-muted leading-normal">
											{t(`botComputer.choiceHint.${c}`)}
										</span>
									</span>
								</label>
							</li>
						))}
					</ul>
				</fieldset>
			)}
			{status && (
				<GroupList>
					<GroupRow
						icon="laptop"
						title={status.title}
						meta={status.meta}
						trailing={
							current !== "none" && (
								<Link to={botComputerPath(botId)} className={LINK_BUTTON}>
									{t("botComputer.open")}
									<Icon name="chevronRight" size={13} aria-hidden />
								</Link>
							)
						}
					/>
				</GroupList>
			)}
			{data?.note && <Callout tone="neutral">{data.note}</Callout>}
			<ErrorText error={put.error} />
			<GroupNote>{t("botComputer.hint")}</GroupNote>
			{data && current !== "none" && !put.isPending && (
				<BotProfileCard botId={botId} computer={data} />
			)}
		</Group>
	);
}

type ProfileMode = Schemas["BrowserProfileAccess"];
const PROFILE_MODES: readonly ProfileMode[] = ["exclusive", "readonly"];

/**
 * 电脑卡里的「浏览器 Profile」（M45）：给这个 Bot 的屏借用一个 Oryn 浏览器 Profile（或不借用），独占或只读。
 * 选中即保存；同一个 Profile 同一时间只能被一块屏独占，被别的屏独占时（409 `profile_in_use`）说明持有者并给「改为只读借用」。
 * 共享电脑上另说明分屏不是隔离。绑定为「不用电脑」时不显示（由调用方判断）。
 */
function BotProfileCard({
	botId,
	computer,
}: {
	botId: string;
	computer: BotComputer;
}): ReactNode {
	const { t } = useTranslation();
	const profiles = useBrowserProfiles();
	const mut = useBotComputerProfile(botId);
	const [conflict, setConflict] = useState<ProfileConflict | null>(null);
	const saved: BotComputerProfileChoice = computer.profileId
		? {
				profileId: computer.profileId,
				mode: computer.profileMode ?? "exclusive",
			}
		: null;
	// 保存中先显示所选的
	const shown = mut.isPending ? (mut.variables ?? null) : saved;
	const list = profiles.data?.profiles ?? [];
	const pick = (choice: BotComputerProfileChoice) => {
		if (choice?.profileId === saved?.profileId && choice?.mode === saved?.mode)
			return;
		setConflict(null);
		mut.mutate(choice, {
			onError: (e) => setConflict(profileConflictOf(e)),
		});
	};
	const options = [
		{ value: "", label: t("botComputer.profile.none") },
		...list.map((p) => ({
			value: p.id,
			label: p.name,
			// 别处持有（独占）的标「使用中」；这块屏自己持有的不标
			...(p.holder && p.id !== saved?.profileId
				? { hint: t("botComputer.profile.inUse") }
				: {}),
		})),
	];
	return (
		<GroupList>
			<GroupRow
				icon="browser"
				title={t("botComputer.profile.title")}
				meta={<span>{t("botComputer.profile.hint")}</span>}
				trailing={
					<>
						{mut.isPending && <Spinner />}
						<Select
							size="sm"
							className="w-44"
							aria-label={t("botComputer.profile.title")}
							value={shown?.profileId ?? ""}
							options={options}
							disabled={mut.isPending || !profiles.data}
							onChange={(id) =>
								pick(
									id
										? { profileId: id, mode: shown?.mode ?? "exclusive" }
										: null,
								)
							}
						/>
					</>
				}
			>
				<div className="flex flex-col gap-2">
					<LoadError query={profiles} />
					{shown && (
						<fieldset
							data-testid="bot-profile-mode"
							disabled={mut.isPending}
							className="flex flex-wrap gap-x-4 gap-y-1.5"
							aria-label={t("botComputer.profile.modeLabel")}
						>
							{PROFILE_MODES.map((m) => (
								// biome-ignore lint/a11y/noLabelWithoutControl: 控件为 Radio 组件（内含原生 input）
								<label
									key={m}
									data-profile-mode={m}
									className="flex cursor-pointer items-center gap-2 text-fg text-sm"
								>
									<Radio
										name={`bot-profile-mode-${botId}`}
										checked={shown.mode === m}
										onChange={() =>
											pick({ profileId: shown.profileId, mode: m })
										}
									/>
									<span>{t(`botComputer.profile.mode.${m}`)}</span>
									<span className="text-xs/normal text-muted">
										{t(`botComputer.profile.modeHint.${m}`)}
									</span>
								</label>
							))}
						</fieldset>
					)}
					{conflict ? (
						<Callout
							tone="warn"
							icon="browser"
							title={t("botComputer.profile.conflictTitle", {
								name: conflict.profileName,
							})}
							actions={
								<Button
									size="sm"
									pending={mut.isPending}
									onClick={() =>
										pick({ profileId: conflict.profileId, mode: "readonly" })
									}
								>
									{t("botComputer.profile.useReadonly")}
								</Button>
							}
						>
							{t("botComputer.profile.conflictHint", {
								holder: holderTitle(conflict.holder, t),
							})}
						</Callout>
					) : (
						<ErrorText error={mut.error} />
					)}
					<p className="text-xs text-muted leading-normal">
						{t("botComputer.profile.leaseNote")}
					</p>
					{computer.shared && (
						<p
							data-testid="bot-screen-isolation"
							className="text-xs text-muted leading-normal"
						>
							{t("botComputer.profile.notIsolation")}
						</p>
					)}
				</div>
			</GroupRow>
		</GroupList>
	);
}

/** `/settings/bots/<id>`：一个 Bot 的身份、技能、备忘与归档。 */
function BotDetail({ botId }: { botId: string }): ReactNode {
	const { t } = useTranslation();
	const q = useBot(botId);
	const name = useBotName(botId);
	const archive = useArchiveToggle();
	const bot = q.data;
	const archived = Boolean(bot?.archivedAt);
	return (
		<>
			<div className="flex flex-col gap-3">
				<Link
					to="/settings/bots"
					className="inline-flex w-fit items-center gap-1 text-muted text-sm hover:text-fg"
				>
					<Icon name="back" size={14} aria-hidden />
					{t("bots.backToList")}
				</Link>
				<div className="flex flex-wrap items-center gap-3">
					<AssistantAvatar botId={botId} size={40} shape="circle" />
					<div className="flex min-w-0 flex-1 flex-col gap-0.5">
						<h2 className="flex min-w-0 items-center gap-2 font-semibold text-base text-fg">
							<span className="truncate">{name}</span>
							{bot?.isPrimary && <Badge>{t("bots.primary")}</Badge>}
							{archived && <Badge tone="warn">{t("bots.archivedBadge")}</Badge>}
						</h2>
						{bot?.title && (
							<p className="truncate text-muted text-sm">{bot.title}</p>
						)}
					</div>
					{!archived && (
						<Link to={botPath(botId)} className={LINK_BUTTON}>
							<Icon name="chats" size={13} aria-hidden />
							{t("bots.openMain")}
						</Link>
					)}
				</div>
				<LoadError query={q} />
			</div>
			{!q.isLoadingError && (
				<>
					<BotIdentityCard key={`identity-${botId}`} botId={botId} />
					<BotSkillsCard key={`skills-${botId}`} botId={botId} />
					<BotNotesCard key={botId} botId={botId} />
					{bot && (
						<BotJournalCard
							key={`journal-${botId}`}
							botId={botId}
							isPrimary={bot.isPrimary}
						/>
					)}
					<BotComputerCard key={`computer-${botId}`} botId={botId} />
					<BotPatrolCard key={`patrol-${botId}`} botId={botId} />
					<BotRecapCard key={`recap-${botId}`} botId={botId} />
					<BotAdvisorCard key={`advisor-${botId}`} botId={botId} />
					<BotReachCard key={`reach-${botId}`} botId={botId} />
					{bot && (
						<BotExportCard
							key={`export-${botId}`}
							botId={botId}
							name={name}
							isPrimary={bot.isPrimary}
						/>
					)}
				</>
			)}
			{bot && !bot.isPrimary && (
				<Group title={t("bots.archiveTitle")}>
					<GroupList>
						<GroupRow
							icon="archive"
							title={archived ? t("bots.archivedState") : t("bots.activeState")}
							meta={<span>{t("bots.archiveConfirmBody")}</span>}
							trailing={
								<Button
									size="sm"
									variant={archived ? "secondary" : "ghost"}
									pending={archive.pending}
									onClick={() =>
										void archive.toggle(bot, name).catch(() => undefined)
									}
								>
									{archived ? t("bots.unarchive") : t("bots.archive")}
								</Button>
							}
						/>
					</GroupList>
					<ErrorText error={archive.error} />
				</Group>
			)}
		</>
	);
}

/** 设置 → Bots：`/settings/bots/import` 是导入页；没有 `:botId` 是列表，有则是该 Bot 的详情。 */
export default function BotsSettings(): ReactNode {
	const { botId } = useParams();
	const importing = useMatch("/settings/bots/import");
	if (importing) return <BotImportPage />;
	return botId ? <BotDetail botId={botId} /> : <BotList />;
}

/** 「全局助手」页里的入口：主 Bot 的身份、技能与备忘都在 Bots 里编辑（一个设置只有一个家）。 */
export function BotsEntryCard(): ReactNode {
	const { t } = useTranslation();
	const name = useBotName(PRIMARY_BOT_ID);
	return (
		<Group title={t("bots.entryTitle")}>
			<GroupList>
				<GroupRow
					leading={<AssistantAvatar size={28} shape="circle" />}
					title={<span className="truncate">{name}</span>}
					meta={<span>{t("bots.entryHint")}</span>}
					trailing={
						<Link
							to={botSettingsPath(PRIMARY_BOT_ID)}
							data-testid="bots-entry"
							className={LINK_BUTTON}
						>
							{t("bots.entryOpen")}
							<Icon name="chevronRight" size={13} aria-hidden />
						</Link>
					}
				/>
			</GroupList>
		</Group>
	);
}
