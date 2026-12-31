/**
 * Bot 右侧栏的「记忆」分页（`RailMemory`）与点开一条后的那一层（`MemoryLayer`）。
 * - 记忆：待确认的明确记忆在最前（记住 / 不要记），然后是明确记忆与自动整理的事实；停用的收在右上角「已停用 N」里。
 *   出处是明确记忆的事实不再列一遍；整理记录收在底部。
 * - 主题：点开看全文，可以重新整理、看历史版本。归档的不列，整理记录里能撤销。
 * - 日志：只有专职 Bot 有。
 * - 忘掉一条自动整理的事实，接口上是按来源遗忘：同一来源写入的内容都会删掉，所以确认里写明来源与后果。
 *   接口不能改事实的正文，所以只有明确记忆能编辑；observation 不能单独停用。
 * 写到一半的新记忆与改到一半的正文留在组件外（`useKeptDraft`）：换分页、收起侧栏后回来接着写。
 * 记忆正文只在内存里（组件状态、查询缓存、草稿），不进地址与本机存储。
 */
import {
	createContext,
	type ReactNode,
	useContext,
	useEffect,
	useRef,
	useState,
} from "react";
import { useTranslation } from "react-i18next";
import { Link, useLocation, useNavigate } from "react-router";
import {
	type BotJournalEntry,
	JOURNAL_PAGE,
	useBotJournal,
	useDeleteBotJournal,
} from "../../api/bot-memory-queries";
import { useBot } from "../../api/bot-queries";
import { ApiError } from "../../api/client";
import {
	type OwnerMemoryChange,
	type OwnerMemoryExplicit,
	type OwnerMemoryFact,
	type OwnerMemoryTopic,
	useApproveOwnerMemoryExplicit,
	useCreateOwnerMemoryExplicit,
	useCurateOwnerMemoryTopics,
	useDeleteOwnerMemoryExplicit,
	useForgetOwnerMemorySource,
	useOwnerMemoryChanges,
	useOwnerMemoryExplicit,
	useOwnerMemoryExplicitBusy,
	useOwnerMemoryFactPages,
	useOwnerMemoryFacts,
	useOwnerMemorySettings,
	useOwnerMemoryTopics,
	useRefreshOwnerMemoryTopic,
	useSetOwnerMemoryFactState,
	useUndoOwnerMemoryChange,
	useUpdateOwnerMemoryExplicit,
} from "../../api/owner-memory-queries";
import { threadPath } from "../../lib/bots";
import { confirmAction } from "../../lib/confirm";
import { clearSent, confirmDiscard } from "../../lib/dialog-draft";
import { formatClock, formatRelative } from "../../lib/format";
import { isImeKeyEvent } from "../../lib/ime";
import { REVEAL_STATE } from "../../lib/intent";
import { parseTitleCard } from "../../lib/title";
import { useDebounced } from "../../lib/use-debounced";
import { MemoryError } from "../../pages/settings/agent/memory/errors";
import { MEMORY_CONTENT_MAX } from "../../pages/settings/agent/memory/GlobalCard";
import { Pager } from "../../pages/settings/agent/memory/rows";
import { threadHref } from "../../pages/settings/agent/memory/shared";
import { TopicVersionsDialog } from "../../pages/settings/agent/memory/TopicVersionsDialog";
import { useKeptDraft } from "../../state/kept-drafts";
import { useIndex } from "../../state/stores";
import { showToast } from "../../state/toasts";
import {
	RAIL_INDENT,
	RAIL_LINK,
	RailChevron,
	RailEmpty,
	RailFold,
	RailRow,
	RailSection,
	RailSeg,
	RailTile,
	type RailTone,
} from "../rail/parts";
import { RailLayer } from "../rail/RailLayer";
import { revealWhenReady } from "../transcript/reveal";
import { Icon, type IconName } from "../ui/icons";
import { Button, ErrorText, TextArea, TextInput } from "../ui/primitives";
import { LoadError, Skeleton } from "../ui/QueryState";

/** 点开的一条：带着列表里那份内容（接口没有读单条的）。只放在组件状态里。 */
export type MemoryRef =
	| { kind: "explicit"; item: OwnerMemoryExplicit }
	| { kind: "fact"; item: OwnerMemoryFact }
	| { kind: "log"; botId: string; item: BotJournalEntry };

type MemoryKind = "explicit" | "found" | "pending" | "log";

const ICON: Record<MemoryKind, IconName> = {
	explicit: "bookmark",
	found: "sparkle",
	pending: "question",
	log: "note",
};

/** 搜索会走向量召回：停下输入再发 */
const SEARCH_DEBOUNCE_MS = 300;
const SEARCH_LIMIT = 30;

/** 「[2026-12-01] 内容」开头的日期前缀（日期另有一处写）。 */
const LOG_DATE = /^\[\d{4}-\d{2}-\d{2}\]\s*/;

/** 今天的写「今天 14:37」，其余写月日，不是今年的加年份。只有日期的字符串按本地日期算；认不出的不写。 */
function memoryDate(at: number | string | undefined, lang: string): string {
	if (at === undefined) return "";
	const dayOnly =
		typeof at === "string" ? /^(\d{4})-(\d{2})-(\d{2})$/.exec(at) : null;
	const d = dayOnly
		? new Date(Number(dayOnly[1]), Number(dayOnly[2]) - 1, Number(dayOnly[3]))
		: new Date(at);
	if (Number.isNaN(d.getTime())) return "";
	const now = new Date();
	if (d.toDateString() === now.toDateString()) {
		const today = new Intl.RelativeTimeFormat(lang, {
			numeric: "auto",
		}).format(0, "day");
		const day = today.charAt(0).toLocaleUpperCase(lang) + today.slice(1);
		return dayOnly ? day : `${day} ${formatClock(d.getTime(), lang)}`;
	}
	return new Intl.DateTimeFormat(lang, {
		month: "short",
		day: "numeric",
		...(d.getFullYear() === now.getFullYear() ? {} : { year: "numeric" }),
	}).format(d);
}

function describe(m: MemoryRef): {
	kind: MemoryKind;
	text: string;
	at: number | string | undefined;
} {
	switch (m.kind) {
		case "explicit":
			return {
				kind: m.item.status === "pending" ? "pending" : "explicit",
				text: m.item.content,
				at: m.item.updatedAt,
			};
		case "fact":
			return { kind: "found", text: m.item.text, at: m.item.mentionedAt };
		case "log":
			return {
				kind: "log",
				text: m.item.text.replace(LOG_DATE, ""),
				at: m.item.date,
			};
	}
}

function useMetaLine(): (m: MemoryRef) => string {
	const { t, i18n } = useTranslation();
	return (m) => {
		const { kind, at } = describe(m);
		const date = memoryDate(at, i18n.language);
		const label = t(`rail.memory.kind.${kind}`);
		return date ? `${label} · ${date}` : label;
	};
}

/** 主人记忆所有 Bot 共用，新记忆的草稿也只有一份。 */
const NEW_DRAFT = "owner-memory:new";
const editDraft = (explicitId: string) => `owner-memory:edit:${explicitId}`;

type Group = "you" | "topic" | "log";

export function RailMemory({
	botId,
	onOpen,
}: {
	botId: string;
	onOpen: (m: MemoryRef) => void;
}): ReactNode {
	const { t } = useTranslation();
	const bot = useBot(botId);
	const settings = useOwnerMemorySettings();
	const [group, setGroup] = useState<Group>("you");
	// 还不知道是不是专职 Bot 时不画「日志」
	const hasLog = bot.data?.isPrimary === false;
	const blocked =
		settings.data && !(settings.data.available && settings.data.enabled);
	const seg =
		blocked && !hasLog ? null : (
			<RailSeg<Group>
				label={t("rail.memory.group")}
				value={group}
				onChange={(g) => setGroup(g)}
				options={[
					{ id: "you", label: t("rail.memory.you") },
					{ id: "topic", label: t("rail.memory.topic") },
					...(hasLog
						? [{ id: "log" as const, label: t("rail.memory.log") }]
						: []),
				]}
			/>
		);
	let body: ReactNode;
	if (group === "log")
		body = (
			<>
				<Head seg={seg} />
				<Journal botId={botId} onOpen={onOpen} />
			</>
		);
	else if (!settings.data)
		body = (
			<>
				<Head seg={seg} />
				<div className="px-2">
					<MemoryError step="ownerLoadSettings" query={settings} />
					{settings.isPending && <Skeleton count={4} />}
				</div>
			</>
		);
	else if (blocked)
		body = (
			<>
				<Head seg={seg} />
				<NotReady available={settings.data.available} />
			</>
		);
	else if (group === "topic")
		body = (
			<>
				<Head seg={seg} />
				<Topics />
			</>
		);
	else body = <Memories seg={seg} onOpen={onOpen} />;
	return <div data-testid="rail-memory">{body}</div>;
}

function Head({
	seg,
	right,
	children,
}: {
	seg: ReactNode;
	right?: ReactNode;
	children?: ReactNode;
}): ReactNode {
	if (!seg && !right && !children) return null;
	return (
		<div className="flex flex-col gap-2 px-2.5 pb-2">
			<div className="flex min-w-0 items-center gap-2">
				{seg}
				{right}
			</div>
			{children}
		</div>
	);
}

/** 没配置（依赖项目记忆）或没打开：各去各的设置页。 */
function NotReady({ available }: { available: boolean }): ReactNode {
	const { t } = useTranslation();
	const navigate = useNavigate();
	return (
		<RailEmpty
			testId="rail-memory-blocked"
			action={t("rail.memory.settings")}
			onAction={() =>
				navigate(
					available ? "/settings/assistant-memory" : "/settings/agent-memory",
				)
			}
		>
			{t(available ? "rail.memory.disabled" : "rail.memory.unavailable")}
		</RailEmpty>
	);
}

// ---------------------------------------------------------------- 记忆

function Memories({
	seg,
	onOpen,
}: {
	seg: ReactNode;
	onOpen: (m: MemoryRef) => void;
}): ReactNode {
	const { t } = useTranslation();
	const [raw, setRaw] = useState("");
	const [off, setOff] = useState(false);
	const [adding, setAdding] = useState(false);
	const [draft] = useKeptDraft(NEW_DRAFT, "");
	const typed = raw.trim();
	const settled = useDebounced(typed, SEARCH_DEBOUNCE_MS);
	const query = typed ? settled : "";

	const explicit = useOwnerMemoryExplicit();
	const pages = useOwnerMemoryFactPages(true);
	const hits = useOwnerMemoryFacts(
		query,
		undefined,
		0,
		SEARCH_LIMIT,
		query !== "",
	);

	const all = pages.data?.pages.flatMap((p) => p.items) ?? [];
	const stopped = all.filter((f) => f.state === "invalidated");
	const facts = (query ? (hits.data?.items ?? []) : all).filter(
		// 明确记忆自己已经列出来了
		(f) => f.state === "valid" && f.provenance.kind !== "explicit",
	);
	const needle = query.toLowerCase();
	const said = (explicit.data?.items ?? []).filter(
		(e) => !needle || e.content.toLowerCase().includes(needle),
	);
	const pending = said.filter((e) => e.status === "pending");
	const rows: MemoryRef[] = [
		...said
			.filter((e) => e.status === "active")
			.map((item) => ({ kind: "explicit" as const, item })),
		...facts.map((item) => ({ kind: "fact" as const, item })),
	];
	const factsQuery = query ? hits : pages;
	const loading = explicit.isPending || factsQuery.isPending;
	const failed = explicit.isLoadingError || factsQuery.isLoadingError;
	const none = rows.length === 0 && pending.length === 0;
	const searchable = typed !== "" || !none;
	const more = !query && pages.hasNextPage;

	if (off)
		return (
			<>
				<Head
					seg={seg}
					right={<OffToggle off onToggle={() => setOff(false)} />}
				/>
				{stopped.length > 0 ? (
					<RailSection label={t("rail.memory.back")}>
						{stopped.map((f) => (
							<StoppedRow
								key={f.id}
								fact={f}
								onOpen={() => onOpen({ kind: "fact", item: f })}
							/>
						))}
					</RailSection>
				) : (
					<RailEmpty>{t("rail.memory.offEmpty")}</RailEmpty>
				)}
				{pages.hasNextPage && <More query={pages} />}
			</>
		);
	return (
		<>
			<Head
				seg={seg}
				right={
					stopped.length > 0 && (
						<OffToggle
							n={`${stopped.length}${pages.hasNextPage ? "+" : ""}`}
							onToggle={() => setOff(true)}
						/>
					)
				}
			>
				{searchable && (
					<div className="relative">
						<Icon
							name="search"
							size={15}
							aria-hidden
							className="pointer-events-none absolute top-1/2 left-3 z-1 -translate-y-1/2 text-faint"
						/>
						<TextInput
							type="search"
							value={raw}
							maxLength={800}
							placeholder={t("rail.memory.search")}
							aria-label={t("rail.memory.search")}
							className="pl-9"
							// 搜索词就是给列表用的，不算没保存的内容
							data-draft-kept=""
							onChange={(e) => setRaw(e.target.value)}
						/>
					</div>
				)}
			</Head>
			{pending.map((e) => (
				<PendingCard
					key={e.id}
					item={e}
					onOpen={() => onOpen({ kind: "explicit", item: e })}
				/>
			))}
			{rows.length > 0 && (
				<RailSection label={t("rail.memory.back")} testId="rail-memory-list">
					{rows.map((m) => (
						<MemoryRow
							key={`${m.kind}:${m.item.id}`}
							memory={m}
							onOpen={() => onOpen(m)}
						/>
					))}
				</RailSection>
			)}
			<div className="flex flex-col gap-2 px-2">
				<MemoryError step="ownerLoadExplicit" query={explicit} />
				<MemoryError step="ownerLoadFacts" query={factsQuery} />
				{loading && <Skeleton count={rows.length > 0 ? 2 : 4} />}
			</div>
			{adding || draft !== "" ? (
				<NewMemory autoFocus={adding} onDone={() => setAdding(false)} />
			) : (
				none &&
				!loading &&
				!failed &&
				!more &&
				(typed ? (
					<RailEmpty
						action={t("rail.memory.clear")}
						onAction={() => setRaw("")}
					>
						{t("rail.memory.noHits", { q: typed })}
					</RailEmpty>
				) : (
					<RailEmpty
						action={t("rail.memory.add")}
						onAction={() => setAdding(true)}
					>
						{t("rail.memory.empty")}
					</RailEmpty>
				))
			)}
			{more && <More query={pages} />}
			{!typed && <Changes />}
		</>
	);
}

function OffToggle({
	off = false,
	n,
	onToggle,
}: {
	off?: boolean;
	n?: string;
	onToggle: () => void;
}): ReactNode {
	const { t } = useTranslation();
	return (
		<button
			type="button"
			data-testid="rail-memory-off"
			className="tap ml-auto shrink-0 rounded-sm px-1 text-[12.5px] text-muted transition-colors duration-150 hover:text-fg"
			onClick={onToggle}
		>
			{off ? t("rail.memory.offBack") : t("rail.memory.off", { n: n ?? "" })}
		</button>
	);
}

function More({
	query,
}: {
	query: { isFetchingNextPage: boolean; fetchNextPage: () => unknown };
}): ReactNode {
	const { t } = useTranslation();
	return (
		<div className="flex justify-center py-2">
			<Button
				size="sm"
				variant="ghost"
				busy={query.isFetchingNextPage}
				onClick={() => void query.fetchNextPage()}
			>
				{t("memoryPage.owner.changes.more")}
			</Button>
		</div>
	);
}

/** 图 + 正文 + 一行说明；正文最多三行，全文点开看。 */
function RowBody({
	icon,
	tone = "neutral",
	text,
	sub,
}: {
	icon: IconName;
	tone?: RailTone;
	text: string;
	sub: string;
}): ReactNode {
	return (
		<>
			<RailTile icon={icon} tone={tone} />
			<span className="min-w-0 flex-1">
				<span
					className={`line-clamp-3 text-[13.5px] leading-[21px] [overflow-wrap:anywhere] ${tone === "faint" ? "text-muted" : "text-fg"}`}
				>
					{text}
				</span>
				<span className="mt-0.5 block text-[12.5px] text-faint leading-[18px]">
					{sub}
				</span>
			</span>
		</>
	);
}

const ROW =
	"flex w-full min-w-0 items-start gap-2.5 rounded-md px-2 py-2.5 text-left transition-colors duration-150 hover:bg-hover";

function MemoryRow({
	memory,
	onOpen,
}: {
	memory: MemoryRef;
	onOpen: () => void;
}): ReactNode {
	const meta = useMetaLine();
	const { kind, text } = describe(memory);
	return (
		<button
			type="button"
			className={ROW}
			data-memory={memory.item.id}
			onClick={onOpen}
		>
			<RowBody icon={ICON[kind]} text={text} sub={meta(memory)} />
		</button>
	);
}

function StoppedRow({
	fact,
	onOpen,
}: {
	fact: OwnerMemoryFact;
	onOpen: () => void;
}): ReactNode {
	const { t } = useTranslation();
	const meta = useMetaLine();
	const set = useSetOwnerMemoryFactState();
	return (
		<div data-memory={fact.id}>
			<div className="flex items-center gap-1">
				<button type="button" className={ROW} onClick={onOpen}>
					<RowBody
						icon={ICON.found}
						tone="faint"
						text={fact.text}
						sub={meta({ kind: "fact", item: fact })}
					/>
				</button>
				{fact.type === "world" && (
					<button
						type="button"
						className={RAIL_LINK}
						disabled={set.isPending}
						onClick={() =>
							set.mutate(
								{ factId: fact.id, body: { state: "valid" } },
								{
									onSuccess: () => {
										showToast({ text: t("rail.memory.done.restore") });
									},
								},
							)
						}
					>
						{t("rail.memory.restore")}
					</button>
				)}
			</div>
			<MemoryError step="ownerSetFactState" error={set.error} />
		</div>
	);
}

function PendingCard({
	item,
	onOpen,
}: {
	item: OwnerMemoryExplicit;
	onOpen: () => void;
}): ReactNode {
	const { t } = useTranslation();
	const meta = useMetaLine();
	const approve = useApproveOwnerMemoryExplicit();
	const drop = useDeleteOwnerMemoryExplicit();
	const busy = useOwnerMemoryExplicitBusy(item.id);
	return (
		<div className="px-2 pb-2">
			<div
				data-pending={item.id}
				className="flex flex-col gap-2.5 rounded-lg bg-raised p-2 shadow-sm ring-1 ring-fg/[0.06] ring-inset"
			>
				<button type="button" className={ROW} onClick={onOpen}>
					<RowBody
						icon={ICON.pending}
						tone="accent"
						text={item.content}
						sub={meta({ kind: "explicit", item })}
					/>
				</button>
				<div className="flex justify-end gap-2 px-1 pb-1">
					<Button
						busy={busy === "delete"}
						disabled={busy !== null && busy !== "delete"}
						onClick={() => drop.mutate(item.id)}
					>
						{t("rail.memory.drop")}
					</Button>
					<Button
						variant="accent"
						busy={busy === "approve"}
						disabled={busy !== null && busy !== "approve"}
						onClick={() => approve.mutate({ explicitId: item.id })}
					>
						{t("rail.memory.keep")}
					</Button>
				</div>
				<MemoryError step="ownerApproveExplicit" error={approve.error} />
				<MemoryError step="ownerDeleteExplicit" error={drop.error} />
			</div>
		</div>
	);
}

/** 就地写字，内容由外面留着。Esc 与「取消」一样：改过先问，且不会连带关掉整层。 */
function Editor({
	text,
	dirty,
	busy,
	autoFocus,
	onText,
	onSave,
	onCancel,
}: {
	text: string;
	dirty: boolean;
	busy: boolean;
	autoFocus: boolean;
	onText: (text: string) => void;
	onSave: () => void;
	onCancel: () => void;
}): ReactNode {
	const { t } = useTranslation();
	const box = useRef<HTMLTextAreaElement>(null);
	const focusAtOpen = useRef(autoFocus);
	useEffect(() => {
		const el = box.current;
		if (!el || !focusAtOpen.current) return;
		el.focus({ preventScroll: true });
		el.setSelectionRange(el.value.length, el.value.length);
	}, []);
	const cancel = async () => {
		if (!dirty || (await confirmDiscard(t))) onCancel();
	};
	return (
		<div className="flex flex-col gap-2">
			<TextArea
				ref={box}
				mono={false}
				aria-label={t("rail.memory.text")}
				data-draft-kept=""
				value={text}
				// 等结果时再写的字无处可存
				readOnly={busy}
				maxLength={MEMORY_CONTENT_MAX}
				rows={4}
				onChange={(e) => onText(e.target.value)}
				onKeyDown={(e) => {
					if (e.key !== "Escape" || isImeKeyEvent(e.nativeEvent)) return;
					e.preventDefault();
					if (!busy) void cancel();
				}}
			/>
			<div className="flex items-center justify-end gap-2">
				<span className="mr-auto text-faint text-xs tabular-nums">
					{text.length} / {MEMORY_CONTENT_MAX}
				</span>
				<Button
					variant="ghost"
					size="sm"
					disabled={busy}
					onClick={() => void cancel()}
				>
					{t("common.cancel")}
				</Button>
				<Button
					variant="primary"
					size="sm"
					busy={busy}
					disabled={!text.trim()}
					onClick={onSave}
				>
					{t("common.save")}
				</Button>
			</div>
		</div>
	);
}

function NewMemory({
	autoFocus,
	onDone,
}: {
	autoFocus: boolean;
	onDone: () => void;
}): ReactNode {
	const create = useCreateOwnerMemoryExplicit();
	const busy = useOwnerMemoryExplicitBusy(null) !== null;
	const [draft, setDraft] = useKeptDraft(NEW_DRAFT, "");
	return (
		<div className="flex flex-col gap-2 px-2.5 py-2">
			<Editor
				text={draft}
				dirty={draft.trim() !== ""}
				busy={busy}
				autoFocus={autoFocus}
				onText={setDraft}
				onSave={() =>
					// 草稿在组件外：等结果时换了分页，存好后也要去掉
					create.mutateAsync(draft.trim()).then(
						() => {
							setDraft(clearSent(draft, ""));
							onDone();
						},
						// 原因由 `create.error` 显示
						() => undefined,
					)
				}
				onCancel={() => {
					setDraft("");
					onDone();
				}}
			/>
			<MemoryError step="ownerCreateExplicit" error={create.error} />
		</div>
	);
}

// ---------------------------------------------------------------- 整理记录

function Changes(): ReactNode {
	const { t } = useTranslation();
	const q = useOwnerMemoryChanges();
	const undo = useUndoOwnerMemoryChange();
	const items = q.data?.pages.flatMap((p) => p.items) ?? [];
	const label = (c: OwnerMemoryChange) =>
		t(`memoryPage.owner.changes.kind.${c.kind}`, {
			subject: c.subject?.trim() || t("memoryPage.owner.changes.unnamed"),
			count: typeof c.after?.deleted === "number" ? c.after.deleted : 0,
		});
	const ask = async (c: OwnerMemoryChange) => {
		const ok = await confirmAction({
			title: t("memoryPage.owner.changes.undoConfirm", { what: label(c) }),
			body: t("memoryPage.owner.changes.undoConfirmBody"),
			action: t("memoryPage.owner.changes.undo"),
		});
		if (ok) undo.mutate(c.id);
	};
	return (
		<div className="mt-4">
			<div className="px-2">
				<MemoryError step="ownerLoadChanges" query={q} />
				<MemoryError step="ownerUndoChange" error={undo.error} />
			</div>
			{items.length > 0 && (
				<RailFold
					testId="rail-memory-changes"
					title={t("memoryPage.owner.changes.title")}
					count={`${items.length}${q.hasNextPage ? "+" : ""}`}
				>
					{items.map((c) => (
						<div
							key={c.id}
							data-change={c.id}
							className="flex items-center gap-1"
						>
							<div className="min-w-0 flex-1">
								<RailRow
									pic={<RailTile icon="sparkle" tone="faint" />}
									title={label(c)}
									clamp
									sub={
										c.undoneAt === undefined
											? `${t(`memoryPage.owner.changes.by.${c.by}`)} · ${formatRelative(c.at)}`
											: t("memoryPage.owner.changes.undone", {
													when: formatRelative(c.undoneAt),
												})
									}
									{...(c.undoneAt === undefined
										? {}
										: { tone: "faint" as const })}
								/>
							</div>
							{c.undoable && c.undoneAt === undefined && (
								<button
									type="button"
									className={RAIL_LINK}
									disabled={undo.isPending}
									onClick={() => void ask(c)}
								>
									{t("memoryPage.owner.changes.undo")}
								</button>
							)}
						</div>
					))}
					{q.hasNextPage && <More query={q} />}
				</RailFold>
			)}
		</div>
	);
}

// ---------------------------------------------------------------- 主题

function Topics(): ReactNode {
	const { t } = useTranslation();
	const q = useOwnerMemoryTopics();
	const curate = useCurateOwnerMemoryTopics();
	const items = (q.data?.items ?? []).filter((x) => x.status === "active");
	const run = () => {
		if (!curate.isPending) curate.mutate();
	};
	const curateLabel = t(
		curate.isPending ? "rail.memory.curating" : "rail.memory.curate",
	);
	const lastError = q.data?.lastCuration?.error;
	return (
		<>
			<div className="flex flex-col gap-2 px-2">
				<MemoryError step="ownerLoadTopics" query={q} />
				<MemoryError step="ownerCurate" error={curate.error} />
				{q.isPending && <Skeleton count={4} />}
			</div>
			{items.length > 0 ? (
				<RailSection label={t("rail.memory.topic")}>
					{lastError && (
						<div className="flex items-center gap-1" title={lastError}>
							<div className="min-w-0 flex-1">
								<RailRow
									pic={<RailTile icon="alert" tone="err" />}
									title={t("rail.memory.curateFailed")}
									sub={lastError}
									tone="err"
								/>
							</div>
							<button
								type="button"
								className={RAIL_LINK}
								disabled={curate.isPending}
								onClick={run}
							>
								{curateLabel}
							</button>
						</div>
					)}
					{items.map((x) => (
						<TopicRow key={x.id} topic={x} />
					))}
				</RailSection>
			) : (
				q.data && (
					<RailEmpty action={curateLabel} onAction={run}>
						{t(
							lastError ? "rail.memory.curateFailed" : "rail.memory.topicEmpty",
						)}
					</RailEmpty>
				)
			)}
		</>
	);
}

function TopicRow({ topic: x }: { topic: OwnerMemoryTopic }): ReactNode {
	const { t } = useTranslation();
	const refresh = useRefreshOwnerMemoryTopic();
	const [open, setOpen] = useState(false);
	const [versions, setVersions] = useState(false);
	const text = x.content?.trim() || t("memoryPage.mental.noContent");
	const meta = [
		x.stale
			? t("rail.memory.stale")
			: x.lastRefreshedAt === undefined
				? t("memoryPage.mental.neverRefreshed")
				: t("rail.memory.refreshedAt", {
						when: formatRelative(x.lastRefreshedAt),
					}),
		x.pinnedVersionId && t("rail.memory.pinned"),
		x.pinnedVersionId &&
			x.newerThanPin &&
			t("memoryPage.owner.topics.newerThanPin"),
	].filter(Boolean);
	return (
		<div data-topic={x.id}>
			<button
				type="button"
				className={ROW}
				aria-expanded={open}
				onClick={() => setOpen(!open)}
			>
				<RailTile icon="box" />
				<span className="min-w-0 flex-1">
					<span className="block truncate font-medium text-[13.5px] text-fg leading-5">
						{x.name}
					</span>
					<span
						className={`text-[13.5px] text-fg leading-[21px] [overflow-wrap:anywhere] ${open ? "block whitespace-pre-wrap" : "line-clamp-2"}`}
					>
						{/* 收起时两行连着读，去掉列表记号 */}
						{open ? text : text.replace(/^\s*[-*]\s+/gm, "")}
					</span>
					<span
						className={`mt-0.5 block text-[12.5px] leading-[18px] ${x.stale ? "text-warn-ink" : "text-faint"}`}
					>
						{meta.join(" · ")}
					</span>
				</span>
				<span className="flex h-5 items-center">
					<RailChevron open={open} />
				</span>
			</button>
			{open && (
				<div className={`flex flex-col gap-2 pt-1.5 pr-2 pb-3 ${RAIL_INDENT}`}>
					<div className="flex flex-wrap gap-2">
						<Button
							busy={refresh.isPending}
							onClick={() =>
								refresh.mutate(x.id, {
									onSuccess: () => {
										showToast({
											text: t("rail.memory.done.refresh", { name: x.name }),
										});
									},
								})
							}
						>
							{t("rail.memory.refresh")}
						</Button>
						<Button onClick={() => setVersions(true)}>
							{t("memoryPage.owner.topics.versions")}
						</Button>
					</div>
					<MemoryError step="ownerRefreshTopic" error={refresh.error} />
				</div>
			)}
			{versions && (
				<TopicVersionsDialog topic={x} onClose={() => setVersions(false)} />
			)}
		</div>
	);
}

// ---------------------------------------------------------------- 日志

function Journal({
	botId,
	onOpen,
}: {
	botId: string;
	onOpen: (m: MemoryRef) => void;
}): ReactNode {
	const { t } = useTranslation();
	const [offset, setOffset] = useState(0);
	const q = useBotJournal(botId, offset);
	const items = q.data?.items ?? [];
	// 删掉本页最后一条后退回上一页
	const emptied =
		q.isSuccess && !q.isPlaceholderData && items.length === 0 && offset > 0;
	useEffect(() => {
		if (emptied) setOffset((o) => Math.max(0, o - JOURNAL_PAGE));
	}, [emptied]);
	if (q.error instanceof ApiError && q.error.code === "bot_memory_unavailable")
		return <NotReady available={false} />;
	return (
		<>
			<div className="px-2">
				<LoadError query={q} />
				{(q.isPending || emptied) && <Skeleton count={4} />}
			</div>
			{items.length > 0 ? (
				<RailSection label={t("rail.memory.log")} testId="rail-memory-journal">
					{items.map((item) => {
						const m: MemoryRef = { kind: "log", botId, item };
						return (
							<MemoryRow key={item.id} memory={m} onOpen={() => onOpen(m)} />
						);
					})}
				</RailSection>
			) : (
				q.data && !emptied && <RailEmpty>{t("rail.memory.logEmpty")}</RailEmpty>
			)}
			{q.data && !emptied && (
				<div className="px-2 pt-2">
					<Pager
						offset={offset}
						page={JOURNAL_PAGE}
						hasMore={q.data.hasMore}
						shown={items.length}
						onOffset={setOffset}
					/>
				</div>
			)}
		</>
	);
}

// ---------------------------------------------------------------- 点开的一层

/** 去来源对话前先露出对话那一面（窄屏侧栏盖着它，来源又正是左边这段时地址不变）。 */
const JumpContext = createContext<(() => void) | undefined>(undefined);

export function MemoryLayer({
	item,
	onBack,
	onJump,
}: {
	onJump?: () => void;
	item: MemoryRef;
	onBack: () => void;
}): ReactNode {
	const { t } = useTranslation();
	const [draft, setDraft] = useKeptDraft<string | null>(
		item.kind === "explicit" ? editDraft(item.item.id) : null,
		null,
	);
	const saving = useOwnerMemoryExplicitBusy(item.item.id) === "update";
	// 正在保存时直接回去，结果出来后草稿自己去掉；失败了还留着
	const back = async () => {
		if (draft !== null && !saving) {
			if (!(await confirmDiscard(t))) return;
			setDraft(null);
		}
		onBack();
	};
	return (
		<JumpContext.Provider value={onJump}>
			<RailLayer
				testId="rail-memory-layer"
				back={t("rail.memory.back")}
				onBack={() => void back()}
			>
				<div className="flex flex-col gap-5 px-4 pt-1 pb-6">
					{item.kind === "explicit" ? (
						<ExplicitView item={item.item} onGone={onBack} />
					) : item.kind === "fact" ? (
						<FactView item={item.item} onGone={onBack} />
					) : (
						<LogView botId={item.botId} item={item.item} onGone={onBack} />
					)}
				</div>
			</RailLayer>
		</JumpContext.Provider>
	);
}

function FullText({ memory }: { memory: MemoryRef }): ReactNode {
	const meta = useMetaLine();
	return (
		<div>
			<p className="m-0 whitespace-pre-wrap font-medium text-base text-fg leading-[26px] [overflow-wrap:anywhere]">
				{describe(memory).text}
			</p>
			<p className="m-0 mt-2 text-[12.5px] text-faint leading-[18px]">
				{meta(memory)}
			</p>
		</div>
	);
}

/** 忘掉前就地确认：写清后果，取消回到原来那排按钮。 */
function ForgetConfirm({
	note,
	action,
	busy,
	onConfirm,
	onCancel,
}: {
	note: string;
	action: string;
	busy: boolean;
	onConfirm: () => void;
	onCancel: () => void;
}): ReactNode {
	const { t } = useTranslation();
	return (
		<div role="alertdialog" aria-label={action} aria-describedby="rail-forget">
			<p id="rail-forget" className="m-0 text-[13.5px] text-fg leading-[21px]">
				{note}
			</p>
			<div className="mt-2.5 flex gap-2">
				<Button variant="danger" busy={busy} onClick={onConfirm}>
					{action}
				</Button>
				<Button disabled={busy} onClick={onCancel} autoFocus>
					{t("common.cancel")}
				</Button>
			</div>
		</div>
	);
}

function ExplicitView({
	item,
	onGone,
}: {
	item: OwnerMemoryExplicit;
	onGone: () => void;
}): ReactNode {
	const { t } = useTranslation();
	const list = useOwnerMemoryExplicit();
	const update = useUpdateOwnerMemoryExplicit();
	const approve = useApproveOwnerMemoryExplicit();
	const del = useDeleteOwnerMemoryExplicit();
	const busy = useOwnerMemoryExplicitBusy(item.id);
	const [mode, setMode] = useState<"" | "edit" | "forget">("");
	// 与原文不同才算草稿
	const [draft, setDraft] = useKeptDraft<string | null>(
		editDraft(item.id),
		null,
	);
	const editing = mode === "edit" || draft !== null;
	const listed = list.data?.items.find((x) => x.id === item.id);
	const e = listed ?? item;
	const pending = e.status === "pending";
	// 在别处删掉了（列表里点的「不要记」刚完成）：这里的按钮都没有对象了
	const gone =
		list.data !== undefined &&
		!listed &&
		!editing &&
		!del.isPending &&
		!del.isSuccess;
	const leave = useRef(onGone);
	leave.current = onGone;
	useEffect(() => {
		if (gone) leave.current();
	}, [gone]);
	const save = () => {
		const content = draft?.trim();
		if (content === undefined || content === e.content) {
			setDraft(null);
			setMode("");
			return;
		}
		// 草稿在组件外：等结果时离开了这一层，存好后也要去掉
		update.mutateAsync({ explicitId: e.id, content }).then(
			() => {
				setDraft(clearSent<string | null>(draft, null));
				setMode("");
			},
			// 原因由 `update.error` 显示
			() => undefined,
		);
	};
	const remove = () =>
		del.mutate(e.id, {
			onSuccess: () => {
				if (!pending) showToast({ text: t("rail.memory.done.forget") });
				onGone();
			},
		});
	return (
		<>
			{!editing && <FullText memory={{ kind: "explicit", item: e }} />}
			<div className="flex flex-col gap-2">
				{editing ? (
					<Editor
						text={draft ?? e.content}
						dirty={draft !== null}
						busy={busy === "update"}
						autoFocus
						onText={(text) => {
							setMode("edit");
							setDraft(text === e.content ? null : text);
						}}
						onSave={save}
						onCancel={() => {
							update.reset();
							setDraft(null);
							setMode("");
						}}
					/>
				) : mode === "forget" ? (
					<ForgetConfirm
						note={t("rail.memory.forgetNote.explicit")}
						action={t("rail.memory.forget")}
						busy={busy === "delete"}
						onConfirm={remove}
						onCancel={() => setMode("")}
					/>
				) : (
					<div className="flex flex-wrap gap-2">
						{pending && (
							<Button
								variant="accent"
								busy={busy === "approve"}
								disabled={busy !== null && busy !== "approve"}
								onClick={() =>
									approve.mutate({ explicitId: e.id }, { onSuccess: onGone })
								}
							>
								{t("rail.memory.keep")}
							</Button>
						)}
						<Button disabled={busy !== null} onClick={() => setMode("edit")}>
							{t("common.edit")}
						</Button>
						<Button
							variant="danger"
							busy={busy === "delete"}
							disabled={busy !== null && busy !== "delete"}
							onClick={pending ? remove : () => setMode("forget")}
						>
							{t(pending ? "rail.memory.drop" : "rail.memory.forget")}
						</Button>
					</div>
				)}
				<MemoryError step="ownerUpdateExplicit" error={update.error} />
				<MemoryError step="ownerApproveExplicit" error={approve.error} />
				<MemoryError step="ownerDeleteExplicit" error={del.error} />
			</div>
			<Source
				threadId={e.sourceThreadId}
				title={e.sourceThreadTitle}
				kind="assistant"
				quote={e.ownerQuote}
			/>
		</>
	);
}

function FactView({
	item: f,
	onGone,
}: {
	item: OwnerMemoryFact;
	onGone: () => void;
}): ReactNode {
	const { t } = useTranslation();
	const set = useSetOwnerMemoryFactState();
	const forget = useForgetOwnerMemorySource();
	const [asking, setAsking] = useState(false);
	const { threadId, threadTitle, threadKind, seqFrom } = f.provenance;
	const stopped = f.state === "invalidated";
	const name = useThreadName(threadTitle);
	const note =
		threadKind === undefined
			? t("rail.memory.forgetNote.gone")
			: t(
					threadKind === "assistant" || threadKind === "space"
						? "rail.memory.forgetNote.conv"
						: "rail.memory.forgetNote.thread",
					{ name },
				);
	return (
		<>
			<FullText memory={{ kind: "fact", item: f }} />
			<div className="flex flex-col gap-2 empty:hidden">
				{asking && threadId ? (
					<ForgetConfirm
						note={note}
						action={t("rail.memory.forget")}
						busy={forget.isPending}
						onConfirm={() =>
							forget.mutate(threadId, {
								onSuccess: (r) => {
									showToast({
										text:
											r.pending > 0
												? t("rail.memory.done.forgetPending", { n: r.pending })
												: t("rail.memory.done.forget"),
									});
									onGone();
								},
							})
						}
						onCancel={() => setAsking(false)}
					/>
				) : (
					(f.type === "world" || threadId) && (
						<>
							<div className="flex flex-wrap gap-2">
								{f.type === "world" && (
									<Button
										busy={set.isPending}
										onClick={() =>
											set.mutate(
												{
													factId: f.id,
													body: { state: stopped ? "valid" : "invalidated" },
												},
												{
													onSuccess: () => {
														showToast({
															text: t(
																stopped
																	? "rail.memory.done.restore"
																	: "rail.memory.done.disable",
															),
														});
														onGone();
													},
												},
											)
										}
									>
										{t(stopped ? "rail.memory.restore" : "rail.memory.disable")}
									</Button>
								)}
								{threadId && (
									<Button
										variant="danger"
										disabled={set.isPending}
										onClick={() => setAsking(true)}
									>
										{t("rail.memory.forget")}
									</Button>
								)}
							</div>
							{f.type === "world" && !stopped && (
								<p className="m-0 text-faint text-xs">
									{t("rail.memory.disableNote")}
								</p>
							)}
						</>
					)
				)}
				<MemoryError step="ownerSetFactState" error={set.error} />
				<MemoryError step="ownerForgetSource" error={forget.error} />
			</div>
			<Source
				threadId={threadId}
				title={threadTitle}
				kind={threadKind}
				seq={seqFrom}
			/>
		</>
	);
}

function LogView({
	botId,
	item,
	onGone,
}: {
	botId: string;
	item: BotJournalEntry;
	onGone: () => void;
}): ReactNode {
	const { t } = useTranslation();
	const del = useDeleteBotJournal(botId);
	const [asking, setAsking] = useState(false);
	return (
		<>
			<FullText memory={{ kind: "log", botId, item }} />
			<div className="flex flex-col items-start gap-2">
				{asking ? (
					<ForgetConfirm
						note={t("rail.memory.forgetNote.log")}
						action={t("common.delete")}
						busy={del.isPending}
						onConfirm={() =>
							del.mutate(item.id, {
								onSuccess: () => {
									showToast({ text: t("rail.memory.done.log") });
									onGone();
								},
							})
						}
						onCancel={() => setAsking(false)}
					/>
				) : (
					<Button variant="danger" onClick={() => setAsking(true)}>
						{t("common.delete")}
					</Button>
				)}
				<ErrorText error={del.error} />
			</div>
			{item.threadId && (
				<div>
					<ThreadLink threadId={item.threadId} kind={undefined}>
						{t("rail.memory.openThread")}
					</ThreadLink>
				</div>
			)}
		</>
	);
}

function useThreadName(title: string | undefined): string {
	const { t } = useTranslation();
	return (title && parseTitleCard(title).text) || t("thread.untitled");
}

/** 来源对话：主人原话（只有明确记忆带着）与跳过去的链接。来源已删除时只说明，不给链接。 */
function Source({
	threadId,
	title,
	kind,
	seq,
	quote,
}: {
	threadId: string | undefined;
	title: string | undefined;
	kind: string | undefined;
	seq?: number | undefined;
	quote?: string | undefined;
}): ReactNode {
	const { t } = useTranslation();
	const name = useThreadName(title);
	if (!threadId && !quote) return null;
	// 线程删掉后接口只剩 id：没有标题也没有种类
	const gone = threadId !== undefined && title === undefined;
	return (
		<section className="flex flex-col items-start gap-2">
			{threadId && (
				<h3 className="m-0 max-w-full truncate font-semibold text-muted text-xs">
					{gone ? t("rail.memory.fromGone") : t("rail.memory.from", { name })}
				</h3>
			)}
			{quote && (
				<blockquote className="m-0 whitespace-pre-wrap border-border-strong border-l-2 pl-3 text-[13.5px] text-fg leading-[21px] [overflow-wrap:anywhere]">
					{quote}
				</blockquote>
			)}
			{threadId && !gone && (
				<ThreadLink threadId={threadId} kind={kind} seq={seq}>
					{t(
						seq === undefined ? "rail.memory.openThread" : "rail.memory.quote",
					)}
				</ThreadLink>
			)}
		</section>
	);
}

/** 打开来源对话；知道是哪一条时停在那里（与命令面板的内容命中同一套定位）。 */
function ThreadLink({
	threadId,
	kind,
	seq,
	children,
}: {
	threadId: string;
	kind: string | undefined;
	seq?: number | undefined;
	children: ReactNode;
}): ReactNode {
	const thread = useIndex((s) => s.threads[threadId]);
	const { pathname } = useLocation();
	const jump = useContext(JumpContext);
	return (
		<Link
			to={thread ? threadPath(thread, pathname) : threadHref(threadId, kind)}
			className={`${RAIL_LINK} -ml-1`}
			{...(seq === undefined ? {} : { state: REVEAL_STATE })}
			onClick={(e) => {
				if (e.metaKey || e.ctrlKey || e.shiftKey) return;
				jump?.();
				if (seq === undefined) return;
				void revealWhenReady(threadId, { entryId: "", seq });
			}}
		>
			{children}
		</Link>
	);
}
