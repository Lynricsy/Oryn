/**
 * orb 里改过的全局配置（`GET threads/{id}/config-copies`）：唤醒时 orb 里的 `~/.omp/agent` 由 Oryn 重写，改过的文件先留底。
 * - `ConfigCopiesBanner`：输入区上方提示一次，说明哪些文件改过、现在用的是哪一份；
 * - `ConfigCopiesRow`：信息面板里的入口，提示关掉之后仍能查看；
 * - 对话框里看差异、复制、下载、删除。内容已由服务端打码；原文可能含密钥，下载前先确认。
 */
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import {
	type ReactNode,
	useEffect,
	useLayoutEffect,
	useRef,
	useState,
} from "react";
import { useTranslation } from "react-i18next";
import { api, rawFetch, type Schemas, unwrap } from "../../api/client";
import { dispositionName, downloadBlob } from "../../lib/artifacts/download";
import { confirmAction } from "../../lib/confirm";
import {
	dismissBanner,
	loadDismissed,
	onDismissedChange,
} from "../../lib/env-banner";
import { formatDateTime, formatShortDateTime } from "../../lib/format";
import { PatchView } from "../changes/FileDiff";
import { CopyButton } from "../ui/CopyButton";
import { Callout } from "../ui/data";
import { Icon } from "../ui/icons";
import { Button, Dialog, ErrorText, IconButton } from "../ui/primitives";
import { LoadError, Skeleton } from "../ui/QueryState";
import { InfoRow, InfoTags, useExpandedKey } from "./info-parts";
import { useOrbOf } from "./ThreadHeader";

type ConfigCopy = Schemas["ConfigCopy"];
type ConfigUnsaved = Schemas["ConfigUnsaved"];

const listKey = (threadId: string) =>
	["threads", threadId, "config-copies"] as const;

/** 留底清单；orb 有推送（唤醒完成、又留了底）时重取。 */
function useConfigCopies(threadId: string) {
	const qc = useQueryClient();
	const orb = useOrbOf(threadId);
	const seen = useRef(orb);
	useEffect(() => {
		if (seen.current === orb) return;
		seen.current = orb;
		void qc.invalidateQueries({ queryKey: listKey(threadId), exact: true });
	}, [orb, qc, threadId]);
	return useQuery({
		queryKey: listKey(threadId),
		queryFn: () =>
			unwrap(
				api.GET("/api/v1/threads/{id}/config-copies", {
					params: { path: { id: threadId } },
				}),
			),
		staleTime: 60_000,
	});
}

function useMarkSeen(threadId: string) {
	const qc = useQueryClient();
	return useMutation({
		mutationFn: () =>
			unwrap(
				api.POST("/api/v1/threads/{id}/config-copies/seen", {
					params: { path: { id: threadId } },
				}),
			),
		onSuccess: () =>
			qc.setQueryData<Schemas["ConfigCopyList"]>(
				listKey(threadId),
				(old) =>
					old && {
						...old,
						copies: old.copies.map((c) => ({ ...c, seen: true })),
					},
			),
	});
}

const MAX_NAMES = 3;

/** 提示里的名字：同一个技能（扩展等）的文件合成它的目录，「skills/x/SKILL.md」与「skills/x/a.png」只写 `skills/x`。 */
function shortNames(files: readonly { path: string }[]): string[] {
	return [
		...new Set(
			files.map(({ path }) => {
				const parts = path.split("/");
				return parts.length > 2 ? parts.slice(0, 2).join("/") : path;
			}),
		),
	];
}

/** 「config.yml、AGENTS.md 等 5 项」。 */
function useNames() {
	const { t } = useTranslation();
	return (files: readonly { path: string }[]) => {
		const names = shortNames(files);
		const shown = names.slice(0, MAX_NAMES).join(t("configCopies.separator"));
		return names.length > MAX_NAMES
			? t("configCopies.andMore", { names: shown, count: names.length })
			: shown;
	};
}

/** 没能留底的提示按文件与原因关闭；原因或文件变了会再提示。 */
const unsavedKey = (files: readonly ConfigUnsaved[]) =>
	`config_unsaved:${files.map((f) => `${f.path}=${f.reason}`).join("|")}`;

export function ConfigCopiesBanner({
	threadId,
}: {
	threadId: string;
}): ReactNode {
	const { t } = useTranslation();
	const names = useNames();
	const list = useConfigCopies(threadId).data;
	const markSeen = useMarkSeen(threadId);
	const [open, setOpen] = useState(false);
	const [dismissed, setDismissed] = useState(() => loadDismissed(threadId));
	useEffect(
		() =>
			onDismissedChange((id, next) => {
				if (id === threadId) setDismissed(next);
			}),
		[threadId],
	);
	const fresh = list?.copies.filter((c) => !c.seen) ?? [];
	const unsaved =
		list && !dismissed.has(unsavedKey(list.unsaved)) ? list.unsaved : [];
	const dismiss = () => {
		if (fresh.length > 0) markSeen.mutate();
		if (unsaved.length > 0) dismissBanner(threadId, unsavedKey(unsaved));
	};
	const dialog = open && (
		<ConfigCopiesDialog threadId={threadId} onClose={() => setOpen(false)} />
	);
	if (fresh.length + unsaved.length === 0) return dialog;
	const of = (...outcomes: ConfigCopy["outcome"][]) =>
		fresh.filter((c) => outcomes.includes(c.outcome));
	const lines = [
		["replaced", of("replaced")],
		["archived", of("archived")],
		["removed", of("removed")],
		["kept", of("kept")],
		["inUse", unsaved.filter((u) => u.inUse)],
		["heldBack", unsaved.filter((u) => !u.inUse)],
	] as const;
	const tone = unsaved.length > 0 ? "warn" : "info";
	return (
		<>
			<div
				role="status"
				data-testid="config-copies-banner"
				className={`flex gap-2.5 px-3.5 py-2.5 text-sm first:rounded-t-[calc(var(--r-xl)-1px)] ${tone === "warn" ? "bg-warn/8" : "bg-accent/6"}`}
			>
				<Icon
					name={tone === "warn" ? "alert" : "file"}
					size={16}
					aria-hidden
					className={`mt-0.5 shrink-0 ${tone === "warn" ? "text-warn" : "text-accent"}`}
				/>
				<div className="min-w-0 flex-1">
					<div className="font-medium">
						{t(
							fresh.length > 0
								? "configCopies.title"
								: "configCopies.unsavedTitle",
						)}
					</div>
					<ul className="m-0 mt-0.5 list-none p-0 text-muted text-xs">
						{lines.map(
							([key, files]) =>
								files.length > 0 && (
									<li key={key} className="[overflow-wrap:anywhere]">
										{t(`configCopies.line.${key}`, { names: names(files) })}
									</li>
								),
						)}
					</ul>
					<div className="mt-2 flex flex-wrap items-center gap-1.5">
						<Button
							size="sm"
							onClick={() => {
								setOpen(true);
								dismiss();
							}}
						>
							{t("configCopies.view")}
						</Button>
						<ErrorText error={markSeen.error} />
					</div>
				</div>
				<IconButton
					icon="close"
					size={14}
					box="sm"
					className="-mt-1 -mr-1.5"
					label={t("common.dismiss")}
					onClick={dismiss}
				/>
			</div>
			{dialog}
		</>
	);
}

/** 信息面板入口行；没有留底也没有没留成的文件时不显示。 */
export function ConfigCopiesRow({ threadId }: { threadId: string }): ReactNode {
	const { t } = useTranslation();
	const { expanded, onToggle } = useExpandedKey("configCopies:expanded");
	const list = useConfigCopies(threadId).data;
	const [open, setOpen] = useState(false);
	const count = (list?.copies.length ?? 0) + (list?.unsaved.length ?? 0);
	if (!list || count === 0) return null;
	return (
		<InfoRow
			icon="file"
			title={t("configCopies.row")}
			testId="config-copies-row"
			expanded={expanded}
			onToggle={onToggle}
			status={<InfoTags meta={t("configCopies.count", { count })} />}
		>
			<div className="flex flex-col items-start gap-2 px-3.5 pb-3">
				<p className="m-0 text-muted text-xs">{t("configCopies.rowHint")}</p>
				<Button size="sm" onClick={() => setOpen(true)}>
					{t("configCopies.view")}
				</Button>
			</div>
			{open && (
				<ConfigCopiesDialog
					threadId={threadId}
					onClose={() => setOpen(false)}
				/>
			)}
		</InfoRow>
	);
}

function ConfigCopiesDialog({
	threadId,
	onClose,
}: {
	threadId: string;
	onClose: () => void;
}) {
	const { t } = useTranslation();
	const query = useConfigCopies(threadId);
	const [current, setCurrent] = useState<string | null>(null);
	const list = query.data;
	return (
		<Dialog
			open
			wide
			unsaved={false}
			onClose={onClose}
			title={t("configCopies.dialogTitle")}
		>
			<div className="flex min-w-0 flex-col gap-3" data-testid="config-copies">
				<p className="m-0 text-muted text-sm">{t("configCopies.intro")}</p>
				<LoadError query={query} />
				{list && list.unsaved.length > 0 && (
					<Callout tone="warn" title={t("configCopies.unsavedTitle")}>
						<ul className="m-0 list-none p-0">
							{list.unsaved.map((u) => (
								<li key={u.path} className="[overflow-wrap:anywhere]">
									<code className="font-mono">{u.path}</code>
									{" · "}
									{t(reasonLabel(u.reason))}
									{t(
										u.inUse
											? "configCopies.unsavedInUse"
											: "configCopies.unsavedHeld",
									)}
								</li>
							))}
						</ul>
					</Callout>
				)}
				{list?.copies.length === 0 && list.unsaved.length === 0 && (
					<p className="m-0 text-faint text-sm">{t("configCopies.empty")}</p>
				)}
				<ul className="m-0 flex list-none flex-col gap-1.5 p-0">
					{list?.copies.map((copy) => (
						<CopyItem
							key={copy.id}
							threadId={threadId}
							copy={copy}
							open={current === copy.id}
							onToggle={() =>
								setCurrent((id) => (id === copy.id ? null : copy.id))
							}
						/>
					))}
				</ul>
			</div>
		</Dialog>
	);
}

const REASONS = ["too_large", "unreadable", "disk_full"] as const;

function reasonLabel(reason: string) {
	const known = REASONS.find((r) => r === reason) ?? "failed";
	return `configCopies.reason.${known}` as const;
}

function CopyItem({
	threadId,
	copy,
	open,
	onToggle,
}: {
	threadId: string;
	copy: ConfigCopy;
	open: boolean;
	onToggle: () => void;
}) {
	const { t } = useTranslation();
	return (
		<li className="min-w-0 rounded-md border border-border">
			<button
				type="button"
				aria-expanded={open}
				onClick={onToggle}
				className="flex min-h-11 w-full items-center gap-2 rounded-md px-3 py-2 text-left transition-colors duration-150 hover:bg-hover"
			>
				<Icon
					name="chevronRight"
					size={12}
					aria-hidden
					className={`shrink-0 text-faint transition-transform duration-150 ${open ? "rotate-90" : ""}`}
				/>
				<span className="min-w-0 flex-1">
					<span className="block font-mono text-sm [overflow-wrap:anywhere]">
						{copy.path}
					</span>
					<span className="block text-muted text-xs">
						{t(`configCopies.outcome.${copy.outcome}`)}
					</span>
				</span>
				<time
					className="shrink-0 text-faint text-xs tabular-nums"
					dateTime={new Date(copy.createdAt).toISOString()}
					title={formatDateTime(copy.createdAt)}
				>
					{formatShortDateTime(copy.createdAt)}
				</time>
			</button>
			{open && <CopyDetail threadId={threadId} copy={copy} />}
		</li>
	);
}

function CopyDetail({
	threadId,
	copy,
}: {
	threadId: string;
	copy: ConfigCopy;
}) {
	const { t } = useTranslation();
	const qc = useQueryClient();
	const path = { id: threadId, copyId: copy.id };
	const query = useQuery({
		queryKey: [...listKey(threadId), copy.id],
		queryFn: () =>
			unwrap(
				api.GET("/api/v1/threads/{id}/config-copies/{copyId}", {
					params: { path },
				}),
			),
		// 内容可能含没认出来的密钥：关掉就不留在内存里
		gcTime: 0,
	});
	const remove = useMutation({
		mutationFn: () =>
			unwrap(
				api.DELETE("/api/v1/threads/{id}/config-copies/{copyId}", {
					params: { path },
				}),
			),
		onSuccess: () =>
			qc.invalidateQueries({ queryKey: listKey(threadId), exact: true }),
	});
	const download = useMutation({
		mutationFn: async (original: boolean) => {
			const res = await rawFetch(
				`/api/v1/threads/${encodeURIComponent(threadId)}/config-copies/${encodeURIComponent(copy.id)}/download${original ? "?original=true" : ""}`,
			);
			downloadBlob(
				await res.blob(),
				dispositionName(res.headers.get("Content-Disposition")) ??
					copy.path.split("/").at(-1) ??
					copy.path,
			);
		},
	});
	const data = query.data;
	const busy = download.isPending || remove.isPending;
	return (
		<div className="flex min-w-0 flex-col gap-2 border-border border-t px-3 py-2.5">
			{query.isPending && <Skeleton variant="text" count={4} />}
			<LoadError query={query} />
			{data?.unavailable && (
				<p className="m-0 text-muted text-xs">
					{t(
						data.unavailable === "too_large"
							? "configCopies.tooLarge"
							: "configCopies.binary",
					)}
				</p>
			)}
			{data?.patch && (
				<>
					<p className="m-0 text-faint text-xs">{t("configCopies.legend")}</p>
					<Patch patch={data.patch} />
				</>
			)}
			{data?.patch === "" && (
				<p className="m-0 text-muted text-xs">
					{t("configCopies.onlySecretsDiffer")}
				</p>
			)}
			{data?.text !== undefined && data.patch === undefined && (
				<pre className="m-0 max-h-[28rem] overflow-auto rounded-md bg-inset px-2.5 py-2 font-mono text-xs">
					{data.text}
				</pre>
			)}
			{data?.text !== undefined && (
				<p className="m-0 text-faint text-xs">
					{data.masked > 0 && t("configCopies.masked", { count: data.masked })}
					{t("configCopies.maskNote")}
				</p>
			)}
			<div className="flex flex-wrap items-center gap-1.5">
				{data?.text !== undefined && (
					<>
						<CopyButton text={data.text} label={t("configCopies.copy")} />
						<Button
							size="sm"
							pending={busy}
							onClick={() => download.mutate(false)}
						>
							{t("configCopies.download")}
						</Button>
					</>
				)}
				<Button
					size="sm"
					pending={busy}
					onClick={async () => {
						if (
							await confirmAction({
								title: t("configCopies.originalConfirm.title"),
								body: t("configCopies.originalConfirm.body"),
								action: t("configCopies.originalConfirm.action"),
							})
						)
							download.mutate(true);
					}}
				>
					{t("configCopies.downloadOriginal")}
				</Button>
				<Button
					size="sm"
					pending={busy}
					onClick={async () => {
						if (
							await confirmAction({
								title: t("configCopies.deleteConfirm.title", {
									path: copy.path,
								}),
								body: t("configCopies.deleteConfirm.body"),
								action: t("configCopies.delete"),
								danger: true,
							})
						)
							remove.mutate();
					}}
				>
					{t("configCopies.delete")}
				</Button>
			</div>
			<ErrorText error={download.error ?? remove.error} />
		</div>
	);
}

/** `PatchView` 在挂载时读滚动容器，等容器挂好再挂它（同 `view/code-blocks` 的 `DiffView`）。 */
function Patch({ patch }: { patch: string }) {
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
