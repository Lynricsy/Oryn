/**
 * 把 orb 里改过的一份配置应用到全局或本项目（`…/config-copies/{copyId}/apply`）。只在主人点了之后做：
 * 先逐处列出差异，由主人勾选；目标也改过的地方默认不勾；含密钥的不能勾。应用后能撤回。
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
import { useThread } from "../../state/thread-store";
import { PatchView } from "../changes/FileDiff";
import { Badge } from "../ui/data";
import { Button, Checkbox, ErrorText, Spinner } from "../ui/primitives";
import { useThreadProject } from "./ThreadHeader";

type ConfigCopy = Schemas["ConfigCopy"];
type Target = Schemas["ConfigApplyTarget"];
type Change = Schemas["ConfigApplyChange"];
type Preview = Schemas["ConfigApplyPreview"];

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
	const project = useThreadProject(useThread(threadId)?.projectId);
	const [target, setTarget] = useState<Target | null>(null);
	return (
		<div className="flex min-w-0 flex-col gap-2 border-border border-t pt-2.5">
			{copy.applied?.map((a) => (
				<AppliedRow key={a.id} threadId={threadId} copy={copy} applied={a} />
			))}
			{target ? (
				<ApplyPanel
					key={target}
					threadId={threadId}
					copy={copy}
					target={target}
					projectName={project?.name ?? ""}
					onClose={() => setTarget(null)}
				/>
			) : (
				<div className="flex flex-wrap items-center gap-1.5">
					<Button size="sm" onClick={() => setTarget("global")}>
						{t("configCopies.apply.toGlobal")}
					</Button>
					{project && (
						<Button size="sm" onClick={() => setTarget("project")}>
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
	copy,
	applied,
}: {
	threadId: string;
	copy: ConfigCopy;
	applied: Schemas["ConfigApplied"];
}) {
	const { t } = useTranslation();
	const qc = useQueryClient();
	const undo = useMutation({
		mutationFn: () =>
			unwrap(
				api.DELETE("/api/v1/threads/{id}/config-copies/{copyId}/apply/{applyId}", {
					params: { path: { id: threadId, copyId: copy.id, applyId: applied.id } },
				}),
			),
		onSuccess: () => qc.invalidateQueries({ queryKey: copiesKey(threadId) }),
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
					disabled={undo.isPending}
					onClick={() => undo.mutate()}
				>
					{t("configCopies.apply.undo")}
				</Button>
			</div>
			<ErrorText error={undo.error} />
		</div>
	);
}

function ApplyPanel({
	threadId,
	copy,
	target,
	projectName,
	onClose,
}: {
	threadId: string;
	copy: ConfigCopy;
	target: Target;
	projectName: string;
	onClose: () => void;
}) {
	const { t } = useTranslation();
	const qc = useQueryClient();
	const path = { id: threadId, copyId: copy.id };
	const query = useQuery({
		queryKey: [...copiesKey(threadId), copy.id, "apply", target],
		queryFn: () =>
			unwrap(
				api.GET("/api/v1/threads/{id}/config-copies/{copyId}/apply", {
					params: { path, query: { target } },
				}),
			),
		// 每次打开都按目标现在的内容重算；看着的时候不自动刷新，免得勾到一半换了内容
		gcTime: 0,
		refetchOnWindowFocus: false,
		refetchOnReconnect: false,
	});
	const apply = useMutation({
		mutationFn: (body: Schemas["ConfigApplyRequest"]) =>
			unwrap(
				api.POST("/api/v1/threads/{id}/config-copies/{copyId}/apply", {
					params: { path },
					body,
				}),
			),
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
	return (
		<section
			className="flex min-w-0 flex-col gap-2"
			data-testid="config-apply"
			aria-busy={query.isFetching}
		>
			<div>
				<h4 className="m-0 font-medium text-sm">
					{target === "global"
						? t("configCopies.apply.titleGlobal")
						: t("configCopies.apply.titleProject", { name: projectName })}
				</h4>
				<p className="m-0 mt-0.5 text-muted text-xs">
					{t(`configCopies.apply.effect.${target}`)}
				</p>
			</div>
			{query.isPending && <Spinner size={14} />}
			<ErrorText error={query.error ?? apply.error} />
			{data && !query.isRefetching && (
				<Choices
					key={data.revision}
					data={data}
					busy={apply.isPending}
					onApply={(accept) =>
						apply.mutate({ target, revision: data.revision, accept })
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

const UNAVAILABLE = [
	"service_config",
	"binary",
	"too_large",
	"invalid_yaml",
] as const;

function Choices({
	data,
	busy,
	onApply,
	onClose,
}: {
	data: Preview;
	busy: boolean;
	onApply: (accept: number[]) => void;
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
		: data.changes.length === 0 && t("configCopies.apply.same");
	return (
		<>
			{nothing && <p className="m-0 text-muted text-xs">{nothing}</p>}
			{data.changes.length > 0 && (
				<p className="m-0 text-faint text-xs">
					{t(`configCopies.apply.hint.${data.mode}`)}
				</p>
			)}
			<ul className="m-0 flex list-none flex-col gap-2 p-0">
				{data.changes.map((c, i) => (
					<ChangeItem
						// biome-ignore lint/suspicious/noArrayIndexKey: 同一版预览里次序不变，下标就是它的身份
						key={i}
						change={c}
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
					{t("configCopies.apply.extras", {
						names: data.extras.join(t("configCopies.separator")),
					})}
				</Note>
			)}
			{data.changes.length > 0 && data.skipped.length > 0 && (
				<Note warn>
					{t("configCopies.apply.skipped", {
						names: data.skipped
							.map((s) => s.path)
							.join(t("configCopies.separator")),
					})}
				</Note>
			)}
			<div className="flex flex-wrap items-center gap-1.5">
				{data.changes.length > 0 && (
					<Button
						size="sm"
						variant="primary"
						disabled={busy || chosen.size === 0}
						onClick={() => onApply([...chosen].sort((a, b) => a - b))}
					>
						{t("configCopies.apply.submit", { count: chosen.size })}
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
	checked,
	disabled,
	onToggle,
}: {
	change: Change;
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
						change.orb === undefined
							? "configCopies.apply.useDeletion"
							: "configCopies.apply.useOrb",
					)}
				</span>
				{change.conflict && (
					<Badge tone="warn">{t("configCopies.apply.conflict")}</Badge>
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

function patchOf({ line = 1, current, orb }: Change): string {
	const rows = (sign: string, text?: string) =>
		text === undefined
			? []
			: text
					.replace(/\n$/, "")
					.split("\n")
					.map((l) => `${sign}${l}`);
	const old = rows("-", current);
	const next = rows("+", orb);
	const range = (n: number) => (n === 0 ? `${line - 1},0` : `${line},${n}`);
	return `@@ -${range(old.length)} +${range(next.length)} @@\n${[...old, ...next].join("\n")}\n`;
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
