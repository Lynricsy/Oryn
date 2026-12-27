/**
 * 身份分组（M9.6 / M13 / M41 / M44），分别挂在各自的设置分区，都是工作台原生（D）的 `Group`：
 * - 默认 Agent 身份（名字 + 头像）→「模型与角色」；
 * - Bot 的身份（名字、头衔、头像、工作内容、persona；主 Bot 的名字与头像留空显示「全局助手」与 sparkle，带底栏预览）→「Bots」里该 Bot 的详情；
 * - 新对话默认对象 →「输入与快捷键」；我的头像 →「账户与设备」。
 * 身份接口是整体替换：每次保存都发完整对象——只改一个字段时其余字段按服务端此刻的值原样带回（见 `useIdentityWriter`），
 * 否则 Bot 自己写的工作内容与 persona 会被改名字的保存清空。
 */

import { type QueryClient, useQueryClient } from "@tanstack/react-query";
import { type ReactNode, useId, useRef, useState } from "react";
import { useTranslation } from "react-i18next";
import type { Schemas } from "../../api/client";
import {
	fetchBot,
	fetchIdentity,
	saveBotIdentity,
	saveComposerPrefs,
	saveIdentity,
	useBotIdentity,
	useBotIdentityRaw,
	useComposerPrefs,
	useIdentity,
} from "../../api/identity-queries";
import { AvatarEditor } from "../../components/settings/AvatarEditor";
import { useAsync } from "../../components/settings/useAsync";
import type { Avatar } from "../../components/ui/AvatarTile";
import {
	AssistantAvatar,
	IdentityAvatar,
} from "../../components/ui/IdentityAvatar";
import {
	Button,
	ErrorText,
	Radio,
	Spinner,
	TextArea,
	TextInput,
} from "../../components/ui/primitives";
import { LoadError } from "../../components/ui/QueryState";
import { UserAvatar } from "../../components/ui/UserAvatar";
import {
	FormField,
	Group,
	GroupList,
	GroupPanel,
	GroupRow,
} from "../../components/ui/workbench";
import { runeCount } from "../../lib/artifacts/editable";
import { PRIMARY_BOT_ID, PRIMARY_CHARACTER } from "../../lib/bots";
import { clearSent, useMounted } from "../../lib/dialog-draft";
import { isImeKeyEvent } from "../../lib/ime";
import { holdsOnUnload, useUnsaved } from "../../lib/leave-page";
import { showToast } from "../../state/toasts";

/** 身份的读写形状；Agent 身份只有名字与头像（缓存里没有的字段，PUT 体里也就不会带）。 */
type Identity = Schemas["AssistantIdentity"];
type AvatarIdentity = Avatar;
type NewThreadTarget = Schemas["ComposerPrefs"]["defaultTarget"];

/** Bot 头衔、工作内容与 persona 的长度上限（Unicode 字符，同服务端）。 */
const TITLE_LIMIT = 80;
export const PERSONA_LIMIT = 30000;

/** 一次身份编辑只是局部意图：改名字、头衔、工作内容、persona 或头像之一。 */
type IdentityPatch =
	| { name: string }
	| { title: string }
	| { duties: string }
	| { persona: string }
	| { avatar: AvatarIdentity };

/** PUT 体：当前身份合并本次改动；文字字段去首尾空白后为空则不带；头像的角色、图片、字形至多其一。 */
function identityBody(
	cur: Identity | undefined,
	patch: IdentityPatch,
): Identity {
	const text = {
		name: cur?.name,
		title: cur?.title,
		duties: cur?.duties,
		persona: cur?.persona,
		...("avatar" in patch ? {} : patch),
	};
	const out: Identity = {};
	for (const k of ["name", "title", "duties", "persona"] as const) {
		const v = text[k]?.trim();
		if (v) out[k] = v;
	}
	const avatar = "avatar" in patch ? patch.avatar : cur;
	if (avatar?.avatarCharacter) out.avatarCharacter = avatar.avatarCharacter;
	else if (avatar?.avatarImage) out.avatarImage = avatar.avatarImage;
	else if (avatar?.avatarIcon) out.avatarIcon = avatar.avatarIcon;
	return out;
}

/** 两个头像是不是同一个：有角色时图片只是它的静态小头像，只比角色。 */
const faceOf = (v: AvatarIdentity) =>
	v.avatarCharacter ?? v.avatarImage ?? v.avatarIcon;

/** 身份写到哪里：`load` 取服务端的当前值，`save` 整体替换并写回缓存。 */
interface IdentityTarget {
	load: () => Promise<Identity>;
	save: (qc: QueryClient, body: Identity) => Promise<void>;
}

const AGENT_TARGET: IdentityTarget = {
	load: () => fetchIdentity("agent"),
	save: (qc, body) => saveIdentity(qc, "agent", body),
};

function botTarget(botId: string): IdentityTarget {
	return {
		load: () =>
			botId === PRIMARY_BOT_ID ? fetchIdentity("assistant") : fetchBot(botId),
		save: (qc, body) => saveBotIdentity(qc, botId, body),
	};
}

/**
 * Agent / Bot 身份的写入。写入串行排队，轮到时才向服务端取最新身份、合并本次改动再发，
 * 不用页面上的旧值——否则头像 PUT 未完成、或别的设备刚改过 persona 时提交名字，会把旧值随整体替换带回去。
 * 排队而不锁输入：等待期间各字段的改动都不丢。
 */
function useIdentityWriter(target: IdentityTarget) {
	const qc = useQueryClient();
	const save = useAsync();
	const queue = useRef<Promise<unknown>>(Promise.resolve());
	/** `when` 在轮到时看最新身份：返回假就不写（仍算成功）。 */
	const write = (
		patch: IdentityPatch,
		when?: (latest: Identity) => boolean,
	): Promise<boolean> => {
		const next = queue.current.then(() =>
			save.run(async () => {
				const latest = await target.load();
				if (when && !when(latest)) return;
				await target.save(qc, identityBody(latest, patch));
			}),
		);
		queue.current = next;
		return next;
	};
	return { busy: save.busy, error: save.error, write };
}

/** 头像种类的一句话：未设置 / 图片 / 字形；还没读到时是「—」，不冒充「未设置」。 */
function AvatarKind({
	value,
	unset,
}: {
	value: AvatarIdentity | undefined;
	unset: string;
}): ReactNode {
	const { t } = useTranslation();
	if (!value) return "—";
	return (
		<>
			{value.avatarCharacter
				? t("appearance.avatarKind.character")
				: value.avatarImage
					? t("appearance.avatarKind.image")
					: value.avatarIcon
						? t("appearance.avatarKind.icon")
						: unset}
		</>
	);
}

/**
 * 单行文字（名字、头衔）：失焦或回车时与服务端值不同才保存（回车即失焦，只走一条保存路径）。
 * `counted` 时标签旁显示字数与上限。还没提交、或提交失败的改动算没保存（离开页面先确认）；
 * 已经交去保存的不拦，离开以后才失败的用轻提示说明。
 */
function LineField({
	label,
	value,
	placeholder,
	maxLength,
	counted,
	className,
	disabled,
	onCommit,
}: {
	label: string;
	value: string | undefined;
	placeholder: string;
	maxLength: number;
	counted?: boolean;
	className: string;
	disabled: boolean;
	onCommit: (text: string) => Promise<boolean>;
}): ReactNode {
	const { t } = useTranslation();
	const [draft, setDraft] = useState(value ?? "");
	/** 已交去保存的内容 */
	const [committed, setCommitted] = useState<string | null>(null);
	// 服务端的值变了（保存的应答、别处改过）：没有没保存的改动时才跟上，正在写的留着
	const [followed, setFollowed] = useState(value ?? "");
	if (followed !== (value ?? "")) {
		setFollowed(value ?? "");
		if (draft === followed || draft === committed) setDraft(value ?? "");
	}
	const dirty = draft.trim() !== (value ?? "");
	const unsaved = dirty && draft !== committed;
	useUnsaved(unsaved);
	const mounted = useMounted();
	const latest = useRef(0);
	return (
		<FormField
			label={label}
			aside={counted ? `${[...draft].length} / ${maxLength}` : undefined}
		>
			{(p) => (
				<TextInput
					{...p}
					className={className}
					maxLength={maxLength}
					placeholder={placeholder}
					disabled={disabled}
					value={draft}
					data-draft-kept={unsaved ? undefined : ""}
					onChange={(e) => setDraft(e.target.value)}
					onBlur={() => {
						if (draft.trim() === (value ?? "")) return;
						setCommitted(draft);
						const turn = ++latest.current;
						// 请求还没回来就刷新、关页面，由浏览器问一句
						const release = holdsOnUnload(() => true);
						void onCommit(draft).then((ok) => {
							release();
							// 之后又交过一次的，以后一次为准
							if (ok || turn !== latest.current) return;
							setCommitted(null);
							if (!mounted.current)
								showToast({
									text: t("identity.lineNotSaved", {
										label,
										text: draft.trim(),
									}),
									tone: "err",
								});
						});
					}}
					onKeyDown={(e) => {
						if (e.key !== "Enter" || isImeKeyEvent(e.nativeEvent)) return;
						e.preventDefault();
						e.currentTarget.blur();
					}}
				/>
			)}
		</FormField>
	);
}

/**
 * Bot 的工作内容与 persona：多行草稿，显式保存（null = 未编辑，显示服务端值；服务端值变了——如 Bot 自己改了——草稿不丢）。
 * 显示字数；超过上限时提示并禁止保存。保存失败时草稿保留，错误由卡片统一显示。
 */
function MultilineField({
	label,
	placeholder,
	hint,
	countTestId,
	value,
	disabled,
	busy,
	onSave,
}: {
	label: string;
	placeholder: string;
	hint: string;
	countTestId: string;
	value: string | undefined;
	disabled: boolean;
	busy: boolean;
	onSave: (text: string) => Promise<boolean>;
}): ReactNode {
	const { t } = useTranslation();
	const [draft, setDraft] = useState<string | null>(null);
	const saved = value ?? "";
	const text = draft ?? saved;
	const count = runeCount(text);
	const over = count > PERSONA_LIMIT;
	const dirty = draft !== null && draft.trim() !== saved;
	useUnsaved(dirty);
	return (
		<FormField label={label}>
			{(p) => (
				<div className="flex flex-col gap-2">
					<TextArea
						{...p}
						mono={false}
						rows={6}
						aria-invalid={over || undefined}
						aria-describedby={`${p.id}-hint`}
						placeholder={placeholder}
						disabled={disabled}
						value={text}
						data-draft-kept={dirty ? undefined : ""}
						onChange={(e) => setDraft(e.target.value)}
					/>
					<p id={`${p.id}-hint`} className="text-xs text-muted leading-normal">
						{hint}
					</p>
					<div className="flex flex-wrap items-center justify-between gap-3 text-xs">
						<span role={over ? "alert" : undefined} className="text-err">
							{over
								? t("identity.personaTooLong", { limit: PERSONA_LIMIT })
								: ""}
						</span>
						<span className="ml-auto flex shrink-0 items-center gap-2">
							<span
								data-testid={countTestId}
								className={`tabular-nums ${over ? "text-err" : "text-faint"}`}
							>
								{count} / {PERSONA_LIMIT}
							</span>
							{dirty && (
								<Button
									size="sm"
									variant="ghost"
									aria-label={t("identity.revertField", { field: label })}
									pending={busy}
									onClick={() => setDraft(null)}
								>
									{t("identity.personaRevert")}
								</Button>
							)}
							<Button
								size="sm"
								variant="primary"
								aria-label={t("identity.saveField", { field: label })}
								pending={busy}
								disabled={!dirty || over || disabled}
								onClick={() =>
									void onSave(text).then((ok) => {
										if (ok) setDraft(clearSent<string | null>(text, null));
									})
								}
							>
								{t("common.save")}
							</Button>
						</span>
					</div>
				</div>
			)}
		</FormField>
	);
}

/** 面板顶部：大头像 + 头像种类 + 一句说明（+ 右侧附加，如底栏预览）。 */
function AvatarHead({
	avatar,
	kind,
	hint,
	aside,
}: {
	avatar: ReactNode;
	kind: ReactNode;
	hint: string;
	aside?: ReactNode;
}): ReactNode {
	return (
		<div className="flex flex-wrap items-center gap-3">
			{avatar}
			<div className="flex min-w-40 flex-1 flex-col gap-0.5">
				<p className="truncate font-[550] text-fg text-sm">{kind}</p>
				<p className="text-xs text-muted leading-normal">{hint}</p>
			</div>
			{aside}
		</div>
	);
}

export function AgentIdentityCard(): ReactNode {
	const { t } = useTranslation();
	const q = useIdentity("agent");
	const save = useIdentityWriter(AGENT_TARGET);
	const cur = q.data;
	return (
		<Group
			id="agent-identity"
			title={t("identity.agentTitle")}
			action={(save.busy || q.isPending) && <Spinner />}
		>
			<GroupPanel>
				<div data-testid="identity-agent" className="flex flex-col gap-4">
					<AvatarHead
						avatar={<IdentityAvatar identity={cur} of="agent" size={40} />}
						kind={
							<AvatarKind
								value={cur}
								unset={t("appearance.avatarKind.default")}
							/>
						}
						hint={t("identity.agentHint")}
					/>
					<LineField
						label={t("identity.name")}
						value={cur?.name}
						placeholder={t("identity.namePlaceholder")}
						maxLength={40}
						className="max-w-72"
						disabled={!cur}
						onCommit={(name) => save.write({ name })}
					/>
					<AvatarEditor
						value={cur}
						busy={save.busy || q.isPending}
						resetLabel={t("appearance.avatarReset")}
						onChange={(avatar) => save.write({ avatar })}
					/>
					<LoadError query={q} />
					<ErrorText error={save.error} />
				</div>
			</GroupPanel>
		</Group>
	);
}

/** 某个 Bot 的身份（M44：设置 → Bots 里该 Bot 的详情）；主 Bot 另带底栏预览。 */
export function BotIdentityCard({ botId }: { botId: string }): ReactNode {
	const { t } = useTranslation();
	const primary = botId === PRIMARY_BOT_ID;
	const own = useBotIdentityRaw(botId);
	const effective = useBotIdentity(botId);
	const save = useIdentityWriter(botTarget(botId));
	const cur = own.data;
	return (
		<Group
			title={t("bots.identityTitle")}
			action={(save.busy || own.isPending) && <Spinner />}
		>
			<GroupPanel>
				<div data-testid="identity-assistant" className="flex flex-col gap-4">
					<AvatarHead
						avatar={<AssistantAvatar size={40} botId={botId} />}
						kind={
							<AvatarKind value={cur} unset={t("identity.assistantDefault")} />
						}
						hint={
							primary ? t("identity.assistantHint") : t("bots.identityHint")
						}
						aside={
							primary && (
								<figure className="m-0 flex flex-col items-center gap-1">
									<div
										data-testid="assistant-tab-preview"
										className="flex w-24 flex-col items-center gap-0.5 rounded-[10px] bg-inset px-2 py-1.5"
									>
										<AssistantAvatar size={20} shape="circle" />
										<span className="max-w-full truncate text-2xs text-fg">
											{effective.name || t("tabBar.assistant")}
										</span>
									</div>
									<figcaption className="text-2xs text-faint">
										{t("identity.tabPreview")}
									</figcaption>
								</figure>
							)
						}
					/>
					<LineField
						label={t("identity.name")}
						value={cur?.name}
						placeholder={
							primary ? t("tabBar.assistant") : t("bots.namePlaceholder")
						}
						maxLength={40}
						className="max-w-72"
						disabled={!cur}
						onCommit={(name) => save.write({ name })}
					/>
					<LineField
						label={t("identity.title")}
						value={cur?.title}
						placeholder={t("identity.titlePlaceholder")}
						maxLength={TITLE_LIMIT}
						counted
						className="max-w-md"
						disabled={!cur}
						onCommit={(title) => save.write({ title })}
					/>
					<AvatarEditor
						characters
						defaultCharacter={primary ? PRIMARY_CHARACTER : undefined}
						value={cur}
						busy={save.busy || own.isPending}
						resetLabel={t("appearance.avatarReset")}
						onChange={async (avatar) => {
							const before = cur ?? {};
							// 主 Bot 恢复默认后，读出来的是缺省角色
							const face =
								faceOf(avatar) ?? (primary ? PRIMARY_CHARACTER : undefined);
							const ok = await save.write({ avatar });
							if (ok)
								showToast({
									id: `bot-avatar-${botId}`,
									text: t("appearance.avatarChanged"),
									action: {
										label: t("appearance.avatarUndo"),
										run: () => {
											let replaced = false;
											void save
												.write({ avatar: before }, (latest) => {
													replaced = faceOf(latest) !== face;
													return !replaced;
												})
												.then((done) => {
													// 可能已经离开这一页，卡片上的错误看不到
													if (!done)
														showToast({
															text: t("appearance.avatarUndoFailed"),
															tone: "err",
														});
													else if (replaced)
														showToast({
															text: t("appearance.avatarUndoStale"),
														});
												});
										},
									},
								});
							return ok;
						}}
					/>
					<MultilineField
						label={t("identity.duties")}
						placeholder={t("identity.dutiesPlaceholder")}
						hint={t("identity.dutiesHint")}
						countTestId="assistant-duties-count"
						value={cur?.duties}
						disabled={!cur}
						busy={save.busy}
						onSave={(duties) => save.write({ duties })}
					/>
					<MultilineField
						label={t("identity.persona")}
						placeholder={t("identity.personaPlaceholder")}
						hint={t("identity.personaHint")}
						countTestId="assistant-persona-count"
						value={cur?.persona}
						disabled={!cur}
						busy={save.busy}
						onSave={(persona) => save.write({ persona })}
					/>
					<LoadError query={own} />
					<ErrorText error={save.error} />
				</div>
			</GroupPanel>
		</Group>
	);
}

const NEW_THREAD_TARGETS: readonly NewThreadTarget[] = ["role", "assistant"];
const NEW_THREAD_ICON = { role: "robot", assistant: "sparkle" } as const;

/** 新对话默认对象（R18）：存在服务端，首屏每次打开都按它预选。一行一个对象，行尾单选。 */
export function NewThreadTargetCard(): ReactNode {
	const { t } = useTranslation();
	const qc = useQueryClient();
	const q = useComposerPrefs();
	const save = useAsync();
	const cur = q.data?.defaultTarget;
	const base = useId();
	return (
		<Group
			id="new-thread-target"
			title={t("identity.newThreadTitle")}
			action={(save.busy || q.isPending) && <Spinner />}
		>
			<div data-testid="identity-new-thread" className="flex flex-col gap-2">
				<GroupList>
					{NEW_THREAD_TARGETS.map((v) => (
						<GroupRow
							key={v}
							icon={NEW_THREAD_ICON[v]}
							title={
								<label htmlFor={`${base}-${v}`} className="cursor-pointer">
									{t(`identity.newThreadTargets.${v}`)}
								</label>
							}
							meta={t(`identity.newThreadTargets.${v}Hint`)}
							trailing={
								<Radio
									id={`${base}-${v}`}
									name={`${base}-target`}
									checked={cur === v}
									disabled={q.isPending || save.busy}
									onChange={() =>
										void save.run(() =>
											saveComposerPrefs(qc, { defaultTarget: v }),
										)
									}
								/>
							}
						/>
					))}
				</GroupList>
				<p className="px-1.5 text-xs text-muted leading-normal">
					{t("identity.newThreadHint")}
				</p>
				<LoadError query={q} />
				<ErrorText error={save.error} />
			</div>
		</Group>
	);
}

export function UserAvatarCard(): ReactNode {
	const { t } = useTranslation();
	const qc = useQueryClient();
	const q = useIdentity("user");
	const save = useAsync();
	return (
		<Group
			id="user-avatar"
			title={t("appearance.userAvatar")}
			action={(save.busy || q.isPending) && <Spinner />}
		>
			<GroupPanel>
				<div data-testid="identity-user" className="flex flex-col gap-4">
					<AvatarHead
						avatar={<UserAvatar size={40} />}
						kind={
							<AvatarKind
								value={q.data}
								unset={t("appearance.userAvatarDefault")}
							/>
						}
						hint={t("appearance.userAvatarHint")}
					/>
					<AvatarEditor
						value={q.data}
						busy={save.busy || q.isPending}
						resetLabel={t("appearance.avatarReset")}
						onChange={(avatar) =>
							save.run(() =>
								saveIdentity(qc, "user", identityBody(undefined, { avatar })),
							)
						}
					/>
					<LoadError query={q} />
					<ErrorText error={save.error} />
				</div>
			</GroupPanel>
		</Group>
	);
}
