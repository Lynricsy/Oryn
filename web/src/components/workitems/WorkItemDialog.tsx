/**
 * 事项对话框（M49）：主线页按 `?item=N` 打开（右栏的行、活动行的 chip、转录里的 `/items/N` 链接、`/items/:n` 路由都到这里）。
 * - 头部：状态点 + 状态、「在等你」、在等什么 / 关闭说明、谁建的、最近活动；「编辑」就地改标题、完成标准、说明。
 * - 改状态：按当前状态给可去的状态。等待必须写单行的等什么（200 字以内），取消必须写理由。关闭被守卫拦下（409
 *   `item_has_open_work`）时列出未完成的工作（取事项现算的 `openWork`，错误体带了就用错误体的），并给「仍要关闭（写理由）」，
 *   以 `force` + 理由再提交；`expectedVersion` 不符（409 `item_changed`）时提示刷新。编辑时只提交主人改过的字段，
 *   没动过的跟着最新的显示，别处也改了同一字段的由主人选用哪份。
 * - 链接：线程链到 `/t/<id>`（标题取索引里的当前标题）；PR 外链到 GitHub，CI 状态写明是缓存；缓存里没有的 PR 如实写「未读取」；
 *   经关联线程现查出来的 PR 标「经 <线程>」。不列 worker。
 * - 事件时间线（从旧到新）与评论框（Ctrl/⌘+Enter 发出）。主人的每次写入服务端都会通知 Bot。
 * - 有没提交的编辑、理由或评论时关闭先确认（`lib/dialog-draft.ts`）。
 * Bot 写的标题、说明、评论与链接标题都是不可信文本：只按纯文本显示。
 */
import { type ReactNode, useEffect, useState } from "react";
import { createPortal } from "react-dom";
import { useTranslation } from "react-i18next";
import { Link } from "react-router";
import { ApiError } from "../../api/client";
import {
	isClosedStatus,
	useCommentWorkItem,
	useUpdateWorkItem,
	useWorkItem,
	useWorkItemEvents,
	type WorkItem,
	type WorkItemEvent,
	type WorkItemLinkView,
	type WorkItemOpenWork,
	type WorkItemPatch,
	type WorkItemStatus,
} from "../../api/workitem-queries";
import {
	confirmDiscard,
	sameDraft,
	useDialogDraft,
} from "../../lib/dialog-draft";
import { formatDateTime, formatRelative } from "../../lib/format";
import { isImeKeyEvent } from "../../lib/ime";
import { parseTitleCard } from "../../lib/title";
import { useIndex } from "../../state/stores";
import { useBotName } from "../assistant/bot-name";
import { useNow } from "../layout/pane-parts";
import { Badge, Callout, StatusDot } from "../ui/data";
import { InfoTip } from "../ui/InfoTip";
import { Icon, type IconName } from "../ui/icons";
import {
	Button,
	Dialog,
	ErrorText,
	Field,
	TextArea,
	TextInput,
} from "../ui/primitives";
import { EmptyLine, QueryState, Skeleton } from "../ui/QueryState";
import { TITLE_LIMIT } from "./WorkItemCreateDialog";
import { prNumber, prSummary, STATUS_TONE, staleDays } from "./work-item-view";

/** 等待说明上限（同服务端）。 */
const WAIT_NOTE_LIMIT = 200;

/** 当前状态 → 可以改去的状态（按钮顺序）。 */
const NEXT: Record<WorkItemStatus, WorkItemStatus[]> = {
	planned: ["working", "waiting", "done", "canceled"],
	working: ["waiting", "done", "planned", "canceled"],
	waiting: ["working", "waiting", "done", "canceled"],
	done: ["working"],
	canceled: ["working"],
};

/** 正在填写的改状态：等待要等什么，取消与强制关闭要理由。 */
interface StatusForm {
	to: WorkItemStatus;
	force: boolean;
	text: string;
	/** 打开这一步时的文字，据此判断写没写过 */
	from: string;
}

/** 改状态按钮的文案键：同一个目标状态从不同的当前状态去，说法不同（重新打开、继续做、改等待说明）。 */
function moveKey(
	from: WorkItemStatus,
	to: WorkItemStatus,
):
	| "start"
	| "resume"
	| "reopen"
	| "wait"
	| "rewait"
	| "done"
	| "cancel"
	| "plan" {
	if (to === "working")
		return isClosedStatus(from)
			? "reopen"
			: from === "waiting"
				? "resume"
				: "start";
	if (to === "waiting") return from === "waiting" ? "rewait" : "wait";
	return to === "done" ? "done" : to === "canceled" ? "cancel" : "plan";
}

function needsText(f: StatusForm): boolean {
	return f.force || f.to === "waiting" || f.to === "canceled";
}

function errorCode(e: unknown): string | undefined {
	return e instanceof ApiError ? e.code : undefined;
}

/** 关闭被拦下时的未完成工作：错误体带了就用它，否则用事项现算的。 */
function blockedWork(e: unknown, item: WorkItem): WorkItemOpenWork[] {
	const body = e instanceof ApiError ? e.body : undefined;
	if (
		body &&
		typeof body === "object" &&
		"openWork" in body &&
		Array.isArray(body.openWork)
	)
		return body.openWork as WorkItemOpenWork[];
	return item.openWork;
}

const LINK_ICON: Record<WorkItemLinkView["kind"], IconName> = {
	thread: "chats",
	pr: "pullRequest",
	url: "globe",
	file: "file",
	todo: "checkSquare",
	schedule: "clock",
	card: "question",
};

/** 链接状态的语气：出错 / CI 失败是红，等你是强调色，其余淡色。 */
function linkTone(l: WorkItemLinkView): string {
	if (l.state === "failed" || l.checks === "failure") return "text-err";
	if (l.state === "needs_you" || l.state === "pending")
		return "text-accent-ink";
	return "text-faint";
}

function ThreadName({ id, title }: { id: string; title?: string }): ReactNode {
	const { t } = useTranslation();
	const thread = useIndex((s) => s.threads[id]);
	return (
		<>
			{(thread && parseTitleCard(thread.title).text) ||
				(title && parseTitleCard(title).text) ||
				t("thread.untitled")}
		</>
	);
}

function LinkRow({ link: l }: { link: WorkItemLinkView }): ReactNode {
	const { t } = useTranslation();
	let name: ReactNode;
	if (l.kind === "thread")
		name = (
			<Link to={`/t/${l.ref}`} className="truncate text-fg hover:underline">
				<ThreadName id={l.ref} title={l.title} />
			</Link>
		);
	else if (l.kind === "pr") {
		const n = prNumber(l.ref);
		const label = `${l.ref.replace(/#\d+$/, "")}${n !== null ? ` #${n}` : ""}`;
		name = l.url ? (
			<a
				href={l.url}
				target="_blank"
				rel="noopener noreferrer"
				className="truncate text-fg hover:underline"
				title={l.title ? `${label} ${l.title}` : label}
			>
				{label}
				{l.title && <span className="text-muted"> {l.title}</span>}
			</a>
		) : (
			<span className="truncate text-fg">{label}</span>
		);
	} else if (l.kind === "url" && /^https?:\/\//i.test(l.ref))
		name = (
			<a
				href={l.ref}
				target="_blank"
				rel="noopener noreferrer"
				className="truncate text-fg hover:underline"
			>
				{l.title || l.ref}
			</a>
		);
	else
		name = (
			<span className="truncate text-fg" title={l.ref}>
				{l.title || (l.kind === "card" ? t("workItems.linkKind.card") : l.ref)}
			</span>
		);
	const state =
		l.kind === "pr"
			? t(`workItems.prState.${prSummary(l)}`)
			: l.state === "none"
				? ""
				: t(`workItems.linkState.${l.state}`);
	return (
		<li
			data-work-item-link={`${l.kind}:${l.ref}`}
			className="flex min-w-0 items-start gap-2.5 py-1.5 text-sm"
		>
			<span className="mt-0.5 grid h-5 w-5 shrink-0 place-items-center">
				<Icon
					name={LINK_ICON[l.kind]}
					size={14}
					aria-hidden
					className="text-faint"
				/>
			</span>
			<span className="flex min-w-0 flex-1 flex-col gap-0.5">
				<span className="flex min-w-0">{name}</span>
				{(state || l.derived) && (
					<span className="flex min-w-0 flex-wrap items-center gap-x-1.5 text-xs">
						{state && <span className={linkTone(l)}>{state}</span>}
						{l.kind === "pr" && l.checkedAt !== undefined && (
							<span className="text-faint" title={formatDateTime(l.checkedAt)}>
								·{" "}
								{t("workItems.checkedAt", {
									when: formatRelative(l.checkedAt),
								})}
							</span>
						)}
						{l.derived && l.viaThreadId && (
							<span className="min-w-0 truncate text-faint">
								· {t("workItems.via")}{" "}
								<Link
									to={`/t/${l.viaThreadId}`}
									className="hover:text-fg hover:underline"
								>
									<ThreadName id={l.viaThreadId} />
								</Link>
							</span>
						)}
					</span>
				)}
			</span>
		</li>
	);
}

function Actor({ e, botId }: { e: WorkItemEvent; botId: string }): ReactNode {
	const { t } = useTranslation();
	const bot = useBotName(e.actorBotId ?? botId, e.actorKind === "bot");
	return (
		<span className="font-medium text-fg">
			{e.actorKind === "owner"
				? t("workItems.actor.owner")
				: e.actorKind === "bot"
					? bot
					: "Oryn"}
		</span>
	);
}

function str(v: unknown): string {
	return typeof v === "string" ? v : "";
}

/** 事件里提到的链接：线程写当前标题，确认卡只写种类（id 读不懂），其余写种类 + 引用。 */
function LinkRefText({
	kind,
	target,
}: {
	kind: string;
	target: string;
}): ReactNode {
	const { t } = useTranslation();
	const label = t(`workItems.linkKind.${kind}`, { defaultValue: kind });
	if (kind === "card") return <span title={target}>{label}</span>;
	return (
		<>
			{label} {kind === "thread" ? <ThreadName id={target} /> : target}
		</>
	);
}

function EventRow({
	e,
	botId,
	now,
}: {
	e: WorkItemEvent;
	botId: string;
	now: number;
}): ReactNode {
	const { t } = useTranslation();
	const d = e.data;
	let what: ReactNode;
	let body = "";
	switch (e.kind) {
		case "made":
			what = t("workItems.event.made");
			break;
		case "edited": {
			const fields = Array.isArray(d.fields) ? d.fields.map(String) : [];
			what = t("workItems.event.edited", {
				fields: fields
					.map((f) => t(`workItems.field.${f}`, { defaultValue: f }))
					.join(t("workItems.event.fieldSep")),
			});
			break;
		}
		case "status": {
			const to = str(d.to);
			what = t("workItems.event.status", {
				to: t(`workItems.status.${to}`, { defaultValue: to }),
			});
			if (d.force === true) what = `${what}${t("workItems.event.forced")}`;
			body = str(d.note) || str(d.reason);
			break;
		}
		case "commented":
			what = t("workItems.event.commented");
			body = str(d.text);
			break;
		default:
			what = (
				<>
					{t(`workItems.event.${e.kind}`)}{" "}
					<LinkRefText kind={str(d.kind)} target={str(d.ref)} />
				</>
			);
	}
	return (
		<li data-work-item-event={e.kind} className="flex flex-col gap-1 py-1.5">
			<span className="flex min-w-0 items-baseline gap-1.5 text-xs">
				<span className="min-w-0 flex-1 text-muted">
					<Actor e={e} botId={botId} /> {what}
				</span>
				<span
					className="shrink-0 text-faint tabular-nums"
					title={formatDateTime(e.createdAt)}
				>
					{formatRelative(e.createdAt, now)}
				</span>
			</span>
			{body && (
				<p
					className={`m-0 whitespace-pre-wrap break-words text-sm ${e.kind === "commented" ? "rounded-md bg-inset px-3 py-2 text-fg" : "text-muted"}`}
				>
					{body}
				</p>
			)}
		</li>
	);
}

function Section({
	title,
	children,
}: {
	title: ReactNode;
	children: ReactNode;
}): ReactNode {
	return (
		<section className="flex flex-col gap-1">
			<h3 className="m-0 font-semibold text-muted text-xs">{title}</h3>
			{children}
		</section>
	);
}

const FIELDS = ["title", "doneMeans", "description"] as const;
type FieldName = (typeof FIELDS)[number];
type Draft = Record<FieldName, string>;

/** 字段的就地编辑。 */
interface Edit {
	/** 编辑框里的内容 */
	form: Draft;
	/** 主人动笔时服务端的值；与 `form` 相同就是没改过 */
	base: Draft;
	/** 上次提交的字段：服务端变成这个值是自己存下的，应答丢了也认得出 */
	sent: Partial<Draft>;
}

const fieldsOf = ({ title, doneMeans, description }: WorkItem): Draft => ({
	title,
	doneMeans,
	description,
});

/** 对上最新的事项：没改过的字段跟着换，已经存下的换基线；两边都改了的不动，留给主人选。 */
function rebase(edit: Edit, item: WorkItem): Edit {
	let next = edit;
	for (const f of FIELDS) {
		const latest = item[f];
		if (latest === edit.base[f]) continue;
		const untouched = edit.form[f] === edit.base[f];
		if (!untouched && latest !== edit.form[f] && latest !== edit.sent[f])
			continue;
		next = {
			...next,
			base: { ...next.base, [f]: latest },
			form: untouched ? { ...next.form, [f]: latest } : next.form,
		};
	}
	return next;
}

/** 编辑途中别处也改了同一字段：给出最新的内容，由主人选用哪份。 */
function FieldConflict({
	label,
	latest,
	onMine,
	onLatest,
}: {
	label: string;
	latest: string;
	onMine: () => void;
	onLatest: () => void;
}): ReactNode {
	const { t } = useTranslation();
	return (
		<div data-testid="work-item-conflict">
			<Callout
				tone="warn"
				role="alert"
				title={t("workItems.conflict.title", { field: label })}
			>
				<span className="block max-h-40 overflow-y-auto whitespace-pre-wrap break-words">
					{latest || t("workItems.conflict.empty")}
				</span>
				<span className="mt-2 flex flex-wrap gap-1.5">
					<Button size="sm" onClick={onMine}>
						{t("workItems.conflict.mine")}
					</Button>
					<Button size="sm" onClick={onLatest}>
						{t("workItems.conflict.latest")}
					</Button>
				</span>
			</Callout>
		</div>
	);
}

function ItemBody({
	item,
	onDirty,
	actions,
}: {
	item: WorkItem;
	/** 有没有没提交的编辑、说明或评论 */
	onDirty: (dirty: boolean) => void;
	/** 对话框标题行右侧的插槽：「编辑」放在关闭旁边 */
	actions: HTMLElement | null;
}): ReactNode {
	const { t } = useTranslation();
	const now = useNow();
	const update = useUpdateWorkItem(item.number);
	const comment = useCommentWorkItem(item.number);
	const events = useWorkItemEvents(item.number);
	const refetchItem = useWorkItem(item.number).refetch;
	const botName = useBotName(item.botId);
	const [form, setForm] = useState<StatusForm | null>(null);
	const [stored, setEdit] = useState<Edit | null>(null);
	const edit = stored && rebase(stored, item);
	if (edit !== stored) setEdit(edit);
	const [text, setText] = useState("");
	const changed = edit
		? FIELDS.filter((f) => edit.form[f] !== edit.base[f])
		: [];
	const conflicts = changed.filter((f) => item[f] !== edit?.base[f]);
	const editing = changed.length > 0;
	const dirty =
		editing || text.trim() !== "" || (form !== null && form.text !== form.from);
	useEffect(() => {
		onDirty(dirty);
	}, [dirty, onDirty]);
	// 被守卫拦下的关闭（保留到用户改走或成功）
	const [blocked, setBlocked] = useState<{
		to: WorkItemStatus;
		work: WorkItemOpenWork[];
	} | null>(null);
	const code = errorCode(update.error);
	const stale = code === "item_changed";
	// 换了一个事项（同一对话框里点链接到另一个）时丢掉没提交的东西
	// biome-ignore lint/correctness/useExhaustiveDependencies: 只随事项编号重置
	useEffect(() => {
		setForm(null);
		setEdit(null);
		setBlocked(null);
		setText("");
		update.reset();
	}, [item.number]);
	const patch = (
		body: Omit<WorkItemPatch, "expectedVersion">,
		done?: () => void,
	) =>
		update.mutate(
			{ expectedVersion: item.version, ...body },
			{
				onSuccess: () => {
					setBlocked(null);
					done?.();
				},
				onError: (e) => {
					if (errorCode(e) === "item_has_open_work" && body.status) {
						setBlocked({ to: body.status, work: blockedWork(e, item) });
						setForm(null);
						void refetchItem();
					}
				},
			},
		);
	const move = (to: WorkItemStatus) => {
		const from = to === "waiting" ? (item.waitNote ?? "") : "";
		const f = { to, force: false, text: from, from };
		if (needsText(f)) setForm(f);
		else patch({ status: to });
	};
	const submitForm = () => {
		if (!form?.text.trim()) return;
		const sent = form.text;
		const v = form.text.trim();
		patch(
			{
				status: form.to,
				...(form.to === "waiting" ? { note: v } : { reason: v }),
				...(form.force ? { force: true } : {}),
			},
			// 等应答时又接着写的留着，此后与刚存下的比
			() =>
				setForm((now) =>
					now && now.text !== sent ? { ...now, from: sent } : null,
				),
		);
	};
	const refresh = () => {
		update.reset();
		setBlocked(null);
		void refetchItem();
		void events.refetch();
	};
	const saveEdit = () => {
		if (!edit?.form.title.trim()) return;
		const { form } = edit;
		const body: Partial<Draft> = {};
		for (const f of changed) {
			const v = f === "title" ? form.title.trim() : form[f];
			if (v !== item[f]) body[f] = v;
		}
		if (Object.keys(body).length === 0) {
			setEdit(null);
			return;
		}
		setEdit({ ...edit, sent: body });
		// 保存途中又改过的留着
		patch(body, () =>
			setEdit((now) => (now && sameDraft(now.form, form) ? null : now)),
		);
	};
	const sendComment = () => {
		const v = text.trim();
		if (!v || comment.isPending) return;
		comment.mutate(v, {
			onSuccess: () => setText((cur) => (cur === text ? "" : cur)),
		});
	};
	const cancelDraft = async () => {
		if (editing && !(await confirmDiscard(t))) return;
		setEdit(null);
	};
	const write = (f: FieldName, v: string) =>
		edit && setEdit({ ...edit, form: { ...edit.form, [f]: v } });
	const conflict = (f: FieldName) =>
		edit &&
		conflicts.includes(f) && (
			<FieldConflict
				label={t(`workItems.field.${f}`)}
				latest={item[f]}
				onMine={() =>
					setEdit({ ...edit, base: { ...edit.base, [f]: item[f] } })
				}
				onLatest={() =>
					setEdit({
						...edit,
						form: { ...edit.form, [f]: item[f] },
						base: { ...edit.base, [f]: item[f] },
					})
				}
			/>
		);
	const closed = isClosedStatus(item.status);
	const days = staleDays(item, now);
	const ownLinks = item.links;
	return (
		<div data-testid="work-item-dialog" className="flex flex-col gap-5">
			<div className="flex flex-col gap-2">
				<div className="flex flex-wrap items-center gap-x-2 gap-y-1 text-xs">
					<span
						data-testid="work-item-status"
						data-status={item.status}
						className="inline-flex items-center gap-1.5 font-medium text-fg"
					>
						<StatusDot tone={STATUS_TONE[item.status]} />
						{t(`workItems.status.${item.status}`)}
					</span>
					{item.needsYou && (
						<Badge tone="accent">{t("workItems.needsYou")}</Badge>
					)}
					<span className="text-faint">
						{t(
							item.createdBy === "owner"
								? "workItems.byOwner"
								: "workItems.byBot",
							{
								bot: botName,
							},
						)}
						{" · "}
						<span title={formatDateTime(item.lastActivityAt)}>
							{t("workItems.lastActivity", {
								when: formatRelative(item.lastActivityAt, now),
							})}
						</span>
					</span>
					{days > 0 && (
						<span className="text-warn-ink">
							{t("workItems.stale", { count: days })}
						</span>
					)}
					{!edit &&
						actions &&
						createPortal(
							<Button
								size="sm"
								icon="edit"
								variant="ghost"
								onClick={() =>
									setEdit({
										form: fieldsOf(item),
										base: fieldsOf(item),
										sent: {},
									})
								}
							>
								{t("common.edit")}
							</Button>,
							actions,
						)}
				</div>
				{item.status === "waiting" && item.waitNote && (
					<p className="m-0 break-words text-muted text-sm">
						{t("workItems.waitingFor", { note: item.waitNote })}
					</p>
				)}
				{closed && item.closeNote && (
					<p className="m-0 break-words text-muted text-sm">
						{t("workItems.closeNote", { note: item.closeNote })}
					</p>
				)}
			</div>
			{stale && (
				<Callout tone="warn" role="alert" title={t("workItems.changedTitle")}>
					<span className="block">{t("workItems.changedBody")}</span>
					<Button
						size="sm"
						icon="refresh"
						className="mt-2"
						data-testid="work-item-refresh"
						onClick={refresh}
					>
						{t("workItems.refresh")}
					</Button>
				</Callout>
			)}
			{edit ? (
				<div className="flex flex-col gap-4">
					<Field label={t("workItems.field.title")}>
						<TextInput
							autoFocus
							maxLength={TITLE_LIMIT}
							value={edit.form.title}
							onChange={(e) => write("title", e.target.value)}
						/>
					</Field>
					{conflict("title")}
					<Field label={t("workItems.field.doneMeans")}>
						<TextArea
							mono={false}
							rows={2}
							value={edit.form.doneMeans}
							onChange={(e) => write("doneMeans", e.target.value)}
						/>
					</Field>
					{conflict("doneMeans")}
					<Field label={t("workItems.field.description")}>
						<TextArea
							mono={false}
							rows={4}
							value={edit.form.description}
							onChange={(e) => write("description", e.target.value)}
						/>
					</Field>
					{conflict("description")}
					<div className="flex justify-end gap-2">
						<Button size="sm" onClick={() => void cancelDraft()}>
							{t("common.cancel")}
						</Button>
						<Button
							size="sm"
							variant="primary"
							pending={update.isPending}
							disabled={!edit.form.title.trim() || conflicts.length > 0}
							onClick={saveEdit}
						>
							{t("common.save")}
						</Button>
					</div>
				</div>
			) : (
				<>
					<Section title={t("workItems.field.doneMeans")}>
						{item.doneMeans.trim() ? (
							<p className="m-0 whitespace-pre-wrap break-words text-fg text-sm">
								{item.doneMeans}
							</p>
						) : (
							<EmptyLine>{t("workItems.noDoneMeans")}</EmptyLine>
						)}
					</Section>
					{item.description.trim() && (
						<Section title={t("workItems.field.description")}>
							<p className="m-0 whitespace-pre-wrap break-words text-fg text-sm">
								{item.description}
							</p>
						</Section>
					)}
				</>
			)}
			<Section title={t("workItems.changeStatus")}>
				<div className="flex flex-wrap gap-2 pt-1">
					{NEXT[item.status].map((to) => (
						<Button
							key={`${to}`}
							size="sm"
							data-move={to}
							variant={form?.to === to && !form.force ? "primary" : "secondary"}
							pending={update.isPending}
							disabled={stale}
							onClick={() => move(to)}
						>
							{t(`workItems.move.${moveKey(item.status, to)}`)}
						</Button>
					))}
				</div>
				{blocked && !form && (
					<Callout tone="warn" role="alert" title={t("workItems.blockedTitle")}>
						<ul
							data-testid="work-item-open-work"
							className="m-0 flex list-none flex-col gap-1 p-0"
						>
							{blocked.work.map((w) => (
								<li key={`${w.kind}:${w.ref}`} className="flex gap-1.5">
									<span className="shrink-0">
										{t(`workItems.openWork.${w.kind}`)}
									</span>
									<span className="min-w-0 truncate">
										{w.kind === "thread" ? (
											<Link to={`/t/${w.ref}`} className="underline">
												<ThreadName id={w.ref} />
											</Link>
										) : (
											w.ref
										)}
									</span>
									<span className="shrink-0 text-faint">
										{t(`workItems.linkState.${w.state}`, {
											defaultValue: w.state,
										})}
									</span>
								</li>
							))}
						</ul>
						<Button
							size="sm"
							className="mt-2"
							data-testid="work-item-force"
							onClick={() =>
								setForm({ to: blocked.to, force: true, text: "", from: "" })
							}
						>
							{t("workItems.forceClose")}
						</Button>
					</Callout>
				)}
				{form && needsText(form) && (
					<form
						data-testid="work-item-status-form"
						className="flex flex-col gap-2 pt-2"
						onSubmit={(e) => {
							e.preventDefault();
							submitForm();
						}}
					>
						<Field
							label={
								form.to === "waiting"
									? t("workItems.waitNoteLabel")
									: form.force
										? t("workItems.forceReasonLabel")
										: t("workItems.cancelReasonLabel")
							}
						>
							{form.to === "waiting" ? (
								<TextInput
									autoFocus
									maxLength={WAIT_NOTE_LIMIT}
									value={form.text}
									placeholder={t("workItems.waitNotePlaceholder")}
									onChange={(e) =>
										setForm({
											...form,
											// 单行：粘贴进来的换行换成空格
											text: e.target.value.replace(/\s*\n\s*/g, " "),
										})
									}
								/>
							) : (
								<TextArea
									autoFocus
									mono={false}
									rows={2}
									value={form.text}
									onChange={(e) => setForm({ ...form, text: e.target.value })}
								/>
							)}
						</Field>
						<div className="flex justify-end gap-2">
							<Button size="sm" onClick={() => setForm(null)}>
								{t("common.cancel")}
							</Button>
							<Button
								size="sm"
								type="submit"
								variant={
									form.force || form.to === "canceled" ? "danger" : "primary"
								}
								pending={update.isPending}
								disabled={!form.text.trim()}
							>
								{form.force
									? t("workItems.forceSubmit")
									: t(`workItems.move.${moveKey(item.status, form.to)}`)}
							</Button>
						</div>
					</form>
				)}
				{!stale && code !== "item_has_open_work" && (
					<ErrorText error={update.error} />
				)}
			</Section>
			<Section title={t("workItems.links")}>
				{ownLinks.length === 0 ? (
					<EmptyLine>{t("workItems.noLinks")}</EmptyLine>
				) : (
					<ul
						data-testid="work-item-links"
						className="m-0 flex list-none flex-col p-0"
					>
						{ownLinks.map((l) => (
							<LinkRow
								key={`${l.kind}:${l.ref}:${l.viaThreadId ?? ""}`}
								link={l}
							/>
						))}
					</ul>
				)}
			</Section>
			<Section title={t("workItems.history")}>
				<QueryState
					query={events}
					skeleton={<Skeleton variant="text" count={3} />}
				>
					{(data) => (
						<ul
							data-testid="work-item-events"
							className="m-0 flex list-none flex-col p-0"
						>
							{data.events.map((e) => (
								<EventRow key={e.id} e={e} botId={item.botId} now={now} />
							))}
						</ul>
					)}
				</QueryState>
				<div className="flex flex-col gap-2 pt-2">
					<TextArea
						mono={false}
						rows={2}
						value={text}
						aria-label={t("workItems.commentLabel")}
						placeholder={t("workItems.commentPlaceholder")}
						onChange={(e) => setText(e.target.value)}
						onKeyDown={(e) => {
							if (isImeKeyEvent(e.nativeEvent)) return;
							if (e.key === "Enter" && (e.metaKey || e.ctrlKey)) {
								e.preventDefault();
								sendComment();
							}
						}}
					/>
					<div className="flex items-center gap-2">
						<span className="min-w-0 flex-1">
							<InfoTip label={t("ui.tipOf", { name: t("workItems.comment") })}>
								{t("workItems.commentHint")}
							</InfoTip>
						</span>
						<Button
							size="sm"
							variant="primary"
							icon="send"
							busy={comment.isPending}
							disabled={!text.trim()}
							onClick={sendComment}
						>
							{t("workItems.comment")}
						</Button>
					</div>
					<ErrorText error={comment.error} />
				</div>
			</Section>
		</div>
	);
}

/** 按编号（或 `wit_` id）打开的事项对话框。 */
export function WorkItemDialog({
	itemRef,
	onClose,
}: {
	itemRef: string;
	onClose: () => void;
}): ReactNode {
	const { t } = useTranslation();
	const item = useWorkItem(itemRef);
	const title = item.data
		? `#${item.data.number} ${item.data.title}`
		: t("workItems.dialogTitle");
	const [dirty, setDirty] = useState(false);
	const { leave } = useDialogDraft(dirty, false, onClose, true);
	const [actions, setActions] = useState<HTMLElement | null>(null);
	return (
		<Dialog
			open
			wide
			wrapTitle
			unsaved={dirty}
			onClose={leave}
			title={title}
			actions={<span ref={setActions} className="-mt-0.5 flex shrink-0" />}
		>
			<QueryState
				query={item}
				skeleton={
					<div className="flex flex-col gap-5">
						<Skeleton variant="text" count={2} />
						<Skeleton variant="block" height={96} />
						<Skeleton variant="text" count={4} />
					</div>
				}
			>
				{(data) => (
					<ItemBody item={data} onDirty={setDirty} actions={actions} />
				)}
			</QueryState>
		</Dialog>
	);
}
