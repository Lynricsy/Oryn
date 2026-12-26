/**
 * 把 orb 里改过的一份配置应用到全局或本项目（`…/config-copies/{copyId}/apply`），以及撤回。只在主人点了之后做：
 * 先说明影响范围、逐处列出差异，由主人勾选；目标也改过的地方默认不勾，含密钥的不能勾。撤回时若别处又改过，同样逐处选。
 */
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import {
	type ReactNode,
	useId,
	useLayoutEffect,
	useRef,
	useState,
} from "react";
import { useTranslation } from "react-i18next";
import { ApiError, api, type Schemas, unwrap } from "../../api/client";
import { formatShortDateTime } from "../../lib/format";
import { useThread } from "../../state/stores";
import { PatchView } from "../changes/FileDiff";
import { Badge } from "../ui/data";
import { Button, Checkbox, ErrorText } from "../ui/primitives";
import { LoadError, Skeleton } from "../ui/QueryState";
import { useThreadProject } from "./ThreadHeader";

type ConfigCopy = Schemas["ConfigCopy"];
type Applied = Schemas["ConfigApplied"];
type Target = Schemas["ConfigApplyTarget"];
type Change = Schemas["ConfigApplyChange"];
type Preview = Schemas["ConfigApplyPreview"];

/** 面板在做的事：应用到哪一层，或撤回哪一次应用。 */
type Job = { target: Target; undo?: Applied };

const APPLY = "/api/v1/threads/{id}/config-copies/{copyId}/apply";
const APPLIED = `${APPLY}/{applyId}` as const;

export const copiesKey = (threadId: string) =>
	["threads", threadId, "config-copies"] as const;

export function ConfigApply({
	threadId,
	copy,
}: {
	threadId: string;
	copy: ConfigCopy;
}): ReactNode {
	const { t } = useTranslation();
	const project = useThreadProject(
		useThread(threadId, (s) => s.thread?.projectId),
	);
	const [job, setJob] = useState<Job | null>(null);
	return (
		<div className="flex min-w-0 flex-col gap-2 border-border border-t pt-2.5">
			{copy.applied?.map((a) => (
				<AppliedRow
					key={a.id}
					threadId={threadId}
					copyId={copy.id}
					applied={a}
					onChoose={() => setJob({ target: a.target, undo: a })}
				/>
			))}
			{job ? (
				<Panel
					key={job.undo?.id ?? job.target}
					threadId={threadId}
					copyId={copy.id}
					job={job}
					onClose={() => setJob(null)}
				/>
			) : (
				<div className="flex flex-wrap items-center gap-1.5">
					<Button size="sm" onClick={() => setJob({ target: "global" })}>
						{t("configCopies.apply.toGlobal")}
					</Button>
					{project && (
						<Button size="sm" onClick={() => setJob({ target: "project" })}>
							{t("configCopies.apply.toProject")}
						</Button>
					)}
				</div>
			)}
		</div>
	);
}

function AppliedRow({
	threadId,
	copyId,
	applied,
	onChoose,
}: {
	threadId: string;
	copyId: string;
	applied: Applied;
	onChoose: () => void;
}) {
	const { t } = useTranslation();
	const qc = useQueryClient();
	const undo = useMutation({
		mutationFn: () =>
			unwrap(
				api.DELETE(APPLIED, {
					params: { path: { id: threadId, copyId, applyId: applied.id } },
				}),
			),
		onSuccess: () =>
			qc.invalidateQueries({ queryKey: copiesKey(threadId), exact: true }),
		// 应用之后别处又改过：不能整个盖回去，列出差异让主人选
		onError: (e) => {
			if (changedSince(e)) onChoose();
		},
	});
	return (
		<div className="flex min-w-0 flex-col gap-1" data-testid="config-applied">
			<div className="flex min-w-0 flex-wrap items-center gap-x-2 gap-y-1 text-sm">
				<span className="min-w-0 flex-1 [overflow-wrap:anywhere]">
					{applied.target === "global"
						? t("configCopies.apply.doneGlobal")
						: t("configCopies.apply.doneProject", {
								name: applied.projectName,
							})}
					<span className="text-faint text-xs">
						{" · "}
						{formatShortDateTime(applied.createdAt)}
					</span>
				</span>
				<Button
					size="sm"
					pending={undo.isPending}
					onClick={() => undo.mutate()}
				>
					{t("configCopies.apply.undo")}
				</Button>
			</div>
			<ErrorText error={changedSince(undo.error) ? null : undo.error} />
		</div>
	);
}

const changedSince = (e: unknown) =>
	e instanceof ApiError && e.code === "config_changed_since";

function Panel({
	threadId,
	copyId,
	job: { target, undo },
	onClose,
}: {
	threadId: string;
	copyId: string;
	job: Job;
	onClose: () => void;
}) {
	const { t } = useTranslation();
	const qc = useQueryClient();
	const path = { id: threadId, copyId };
	const query = useQuery({
		queryKey: [...copiesKey(threadId), copyId, "apply", undo?.id ?? target],
		queryFn: () =>
			unwrap(
				undo
					? api.GET(APPLIED, {
							params: { path: { ...path, applyId: undo.id } },
						})
					: api.GET(APPLY, { params: { path, query: { target } } }),
			),
		// 每次打开都按目标现在的内容重算；看着的时候不自动刷新，免得勾到一半换了内容
		gcTime: 0,
		refetchOnWindowFocus: false,
		refetchOnReconnect: false,
	});
	const submit = useMutation({
		mutationFn: async (body: Schemas["ConfigUndoRequest"]) => {
			if (undo)
				await unwrap(
					api.POST(APPLIED, {
						params: { path: { ...path, applyId: undo.id } },
						body,
					}),
				);
			else
				await unwrap(
					api.POST(APPLY, { params: { path }, body: { ...body, target } }),
				);
		},
		onSuccess: async () => {
			await qc.invalidateQueries({
				queryKey: copiesKey(threadId),
				exact: true,
			});
			onClose();
		},
		onError: (e) => {
			// 目标刚刚又变过：换成最新的差异，重新勾选
			if (e instanceof ApiError && e.code === "config_changed")
				void query.refetch();
		},
	});
	const data = query.data;
	const kind = undo ? "undo" : target;
	return (
		<section
			className="flex min-w-0 flex-col gap-2"
			data-testid="config-apply"
			aria-busy={query.isFetching}
		>
			<div className="flex flex-col gap-0.5">
				<h4 className="m-0 font-medium text-sm">
					{t(`configCopies.apply.title.${kind}`)}
				</h4>
				{undo && (
					<p className="m-0 text-muted text-xs">
						{t("configCopies.apply.changedSince")}
					</p>
				)}
				{data && <Reach target={target} reach={data.reach} />}
			</div>
			{query.isFetching && <Skeleton variant="text" count={4} />}
			<LoadError query={query} />
			<ErrorText error={submit.error} />
			{data && !query.isRefetching && (
				<Choices
					key={data.revision}
					data={data}
					undo={!!undo}
					busy={submit.isPending}
					onSubmit={(accept) =>
						submit.mutate({ revision: data.revision, accept })
					}
					onClose={onClose}
				/>
			)}
			{!data && (
				<div>
					<Button size="sm" onClick={onClose}>
						{t("common.cancel")}
					</Button>
				</div>
			)}
		</section>
	);
}

const MAX_PROJECTS = 5;

/** 影响哪些项目、多少个 orb，什么时候生效。 */
function Reach({ target, reach }: { target: Target; reach: Preview["reach"] }) {
	const { t } = useTranslation();
	const names = reach.projects
		.slice(0, MAX_PROJECTS)
		.join(t("configCopies.separator"));
	return (
		<ul
			className="m-0 list-none p-0 text-muted text-xs [overflow-wrap:anywhere]"
			data-testid="config-reach"
		>
			<li>
				{target === "project"
					? t("configCopies.apply.reach.project", { names })
					: reach.projects.length === 0
						? t("configCopies.apply.reach.everything")
						: reach.projects.length > MAX_PROJECTS
							? t("configCopies.apply.reach.globalMore", {
									names,
									total: reach.projects.length,
								})
							: t("configCopies.apply.reach.global", { names })}
			</li>
			<li>
				{t(
					reach.later > 0
						? "configCopies.apply.reach.orbs"
						: "configCopies.apply.reach.orbsNow",
					{ running: reach.running, later: reach.later },
				)}
			</li>
			<li>{t("configCopies.apply.reach.restart")}</li>
		</ul>
	);
}

const UNAVAILABLE = [
	"service_config",
	"binary",
	"too_large",
	"invalid_yaml",
] as const;

function Choices({
	data,
	undo,
	busy,
	onSubmit,
	onClose,
}: {
	data: Preview;
	undo: boolean;
	busy: boolean;
	onSubmit: (accept: number[]) => void;
	onClose: () => void;
}) {
	const { t } = useTranslation();
	const [chosen, setChosen] = useState<ReadonlySet<number>>(
		() =>
			new Set(
				data.changes.flatMap((c, i) => (c.conflict || c.secret ? [] : [i])),
			),
	);
	const toggle = (i: number) =>
		setChosen((old) => {
			const next = new Set(old);
			if (!next.delete(i)) next.add(i);
			return next;
		});
	const why = UNAVAILABLE.find((r) => r === data.unavailable);
	const nothing = data.unavailable
		? t(`configCopies.apply.unavailable.${why ?? "not_supported"}`)
		: data.changes.length === 0 &&
			t(undo ? "configCopies.apply.sameUndo" : "configCopies.apply.same");
	return (
		<>
			{nothing && <p className="m-0 text-muted text-xs">{nothing}</p>}
			{data.changes.length > 0 && (
				<p className="m-0 text-faint text-xs">
					{t(
						undo
							? "configCopies.apply.hint.undo"
							: `configCopies.apply.hint.${data.mode}`,
					)}
				</p>
			)}
			<ul className="m-0 flex list-none flex-col gap-2 p-0">
				{data.changes.map((c, i) => (
					<ChangeItem
						// biome-ignore lint/suspicious/noArrayIndexKey: 同一版预览里次序不变，下标就是它的身份
						key={i}
						change={c}
						undo={undo}
						checked={chosen.has(i)}
						disabled={busy}
						onToggle={() => toggle(i)}
					/>
				))}
			</ul>
			{data.deletions > 0 && (
				<Note>
					{t("configCopies.apply.deletions", { count: data.deletions })}
				</Note>
			)}
			{data.changes.length > 0 && data.extras.length > 0 && (
				<Note>
					{t(
						undo
							? "configCopies.apply.extrasUndo"
							: "configCopies.apply.extras",
						{
							names: data.extras.join(t("configCopies.separator")),
						},
					)}
				</Note>
			)}
			{data.changes.length > 0 && data.skipped.length > 0 && (
				<Note warn>
					{t(
						undo
							? "configCopies.apply.skippedUndo"
							: "configCopies.apply.skipped",
						{
							names: data.skipped
								.map((s) => s.path)
								.join(t("configCopies.separator")),
						},
					)}
				</Note>
			)}
			<div className="flex flex-wrap items-center gap-1.5">
				{data.changes.length > 0 && (
					<Button
						size="sm"
						variant="primary"
						pending={busy}
						disabled={chosen.size === 0}
						onClick={() => onSubmit([...chosen].sort((a, b) => a - b))}
					>
						{t(
							undo
								? "configCopies.apply.submitUndo"
								: "configCopies.apply.submit",
							{ count: chosen.size },
						)}
					</Button>
				)}
				<Button size="sm" disabled={busy} onClick={onClose}>
					{t(data.changes.length > 0 ? "common.cancel" : "common.close")}
				</Button>
			</div>
		</>
	);
}

function Note({ warn, children }: { warn?: boolean; children: ReactNode }) {
	return (
		<p
			className={`m-0 text-xs [overflow-wrap:anywhere] ${warn ? "text-warn" : "text-muted"}`}
		>
			{children}
		</p>
	);
}

function ChangeItem({
	change,
	undo,
	checked,
	disabled,
	onToggle,
}: {
	change: Change;
	undo: boolean;
	checked: boolean;
	disabled: boolean;
	onToggle: () => void;
}) {
	const { t } = useTranslation();
	const id = useId();
	return (
		<li className="min-w-0 rounded-md border border-border">
			<label
				htmlFor={id}
				className="flex min-h-11 flex-wrap items-center gap-2 px-2.5 py-1.5 text-sm"
			>
				<Checkbox
					id={id}
					checked={checked}
					disabled={disabled || change.secret}
					onChange={onToggle}
				/>
				<span>
					{t(
						change.next === undefined
							? "configCopies.apply.useDeletion"
							: undo
								? "configCopies.apply.useBefore"
								: "configCopies.apply.useOrb",
					)}
				</span>
				{change.conflict && (
					<Badge tone="warn">
						{t(
							undo
								? "configCopies.apply.conflictUndo"
								: "configCopies.apply.conflict",
						)}
					</Badge>
				)}
			</label>
			{change.secret && (
				<p className="m-0 px-2.5 pb-2 text-warn text-xs">
					{t("configCopies.apply.secret")}
				</p>
			)}
			<Patch patch={patchOf(change)} />
		</li>
	);
}

function patchOf({ line = 1, current, next }: Change): string {
	const rows = (sign: string, text?: string) =>
		text === undefined
			? []
			: text
					.replace(/\n$/, "")
					.split("\n")
					.map((l) => `${sign}${l}`);
	const old = rows("-", current);
	const added = rows("+", next);
	const range = (n: number) => (n === 0 ? `${line - 1},0` : `${line},${n}`);
	return `@@ -${range(old.length)} +${range(added.length)} @@\n${[...old, ...added].join("\n")}\n`;
}

/** `PatchView` 在挂载时读滚动容器，等容器挂好再挂它（同 `view/code-blocks` 的 `DiffView`）。 */
export function Patch({ patch }: { patch: string }): ReactNode {
	const scrollRef = useRef<HTMLDivElement>(null);
	const [ready, setReady] = useState(false);
	useLayoutEffect(() => setReady(true), []);
	return (
		<div
			ref={scrollRef}
			className="max-h-[28rem] min-w-0 overflow-auto rounded-md bg-inset"
		>
			{ready && (
				<PatchView
					diff={{ path: "", kind: "text", patch, truncated: false }}
					error={null}
					scrollRef={scrollRef}
				/>
			)}
		</div>
	);
}
