/** 确认框里的主角：要删的就是这一件，看图就认得出，不用读标题里的一长串名字。 */
import { type QueryClient, useQuery } from "@tanstack/react-query";
import type { TFunction } from "i18next";
import { type ReactNode, useEffect, useState } from "react";
import { useTranslation } from "react-i18next";
import {
	type Attachment,
	attachmentContentUrl,
	listThreadAttachments,
} from "../../lib/attachments";
import { confirmAction } from "../../lib/confirm";
import { formatBytes, formatDateTime, formatRelative } from "../../lib/format";
import { threadOrbNow } from "../../lib/orb-swap";
import { parseTitleCard } from "../../lib/title";
import { useIndex } from "../../state/stores";
import { ThreadFace } from "../rail/thread-face";
import "../rail/rail.css";
import { FileTypeIcon } from "../ui/FileTypeIcon";
import { Icon } from "../ui/icons";
import { OrbBead } from "../ui/OrbBead";

const filesQuery = (threadId: string) => ({
	queryKey: ["attachments", threadId],
	queryFn: () => listThreadAttachments(threadId),
});

/** 谁在做、标题、带着什么 */
function ThreadArt({ id }: { id: string }): ReactNode {
	const { t } = useTranslation();
	const thread = useIndex((s) => s.threads[id]);
	const orb = useIndex((s) =>
		thread?.orbId ? s.orbs[thread.orbId] : undefined,
	);
	const files = useQuery({ ...filesQuery(id), staleTime: FILES_FRESH }).data;
	if (!thread) return null;
	return (
		<div className="flex items-center gap-3 rounded-lg bg-inset p-3">
			<ThreadFace thread={thread} size={40} />
			<div className="min-w-0 flex-1">
				<p className="line-clamp-2 break-words font-semibold text-[15px] text-fg leading-snug">
					{parseTitleCard(thread.title).text || t("thread.untitled")}
				</p>
				<p className="mt-1 flex items-center gap-3 overflow-hidden whitespace-nowrap text-muted text-xs tabular-nums">
					{!!files?.length && (
						<span className="inline-flex items-center gap-1">
							<Icon name="attach" size={12} aria-hidden />
							{t("attachments.count", { count: files.length })}
						</span>
					)}
					{orb && (
						<span className="inline-flex items-center gap-1">
							<OrbBead state={orb.state} />
							{orb.type}
						</span>
					)}
					<span>{formatRelative(thread.updatedAt, Date.now())}</span>
				</p>
			</div>
		</div>
	);
}

/** 打开前最多等附件列表这么久 */
const FILES_WAIT = 200;
/** 这么久之内取过的直接用 */
const FILES_FRESH = 60_000;

let asking = false;

/**
 * 删线程前问一句：会没的、不动的都写清（服务端见 internal/threads 的 `deleteThread`）。
 * 有分叉出去的线程还在用它的附件才说那边也会没；来不及知道有没有就写成「如果有」。
 * 框开了之后不再改：一变高「删除」就跟着挪，容易点错。
 */
export async function confirmDeleteThread(
	t: TFunction,
	client: QueryClient,
	id: string,
	title: string,
): Promise<boolean> {
	// 等的时候又点了一次
	if (asking) return false;
	asking = true;
	const files = await Promise.race([
		client
			.fetchQuery({ ...filesQuery(id), staleTime: FILES_FRESH })
			.catch(() => undefined),
		new Promise<undefined>((done) => setTimeout(done, FILES_WAIT)),
	]);
	asking = false;
	const forks = files
		? files.some((a) => a.inForks) && t("thread.deleteForksLose")
		: t("thread.deleteForksMayLose");
	const orb = threadOrbNow(id);
	return confirmAction({
		title: t("thread.deleteConfirm", { title }),
		art: {
			title: t("thread.deleteThis"),
			picture: <ThreadArt id={id} />,
		},
		body: (
			<>
				{t(
					orb?.kind === "runner"
						? "thread.deleteConfirmBodyRunner"
						: orb?.missing
							? "thread.deleteConfirmBodyMissing"
							: "thread.deleteConfirmBody",
				)}
				{forks && <span className="mt-2 block">{forks}</span>}
			</>
		),
		action: t("common.delete"),
		danger: true,
	});
}

/** 读开头这么多字节就够铺满缩略图 */
const HEAD_BYTES = 600;
/** 再大的只画类型图标：服务器不支持只取一段时也不会把整个文件拉下来 */
const HEAD_MAX = 1 << 20;
const isText = (a: Attachment) =>
	/^text\/|[/+](json|xml|yaml|x-yaml|toml|javascript)$/.test(a.mime) ||
	/\.(log|md|txt|json|ya?ml|toml|csv|tsv|diff|patch)$/i.test(a.name);

/** 文字附件的开头；读不到就是空串 */
function useHead(a: Attachment): string {
	const [head, setHead] = useState("");
	const on = isText(a) && a.size > 0 && a.size <= HEAD_MAX;
	useEffect(() => {
		if (!on) return;
		const stop = new AbortController();
		void (async () => {
			const res = await fetch(attachmentContentUrl(a.id), {
				headers: { Range: `bytes=0-${HEAD_BYTES - 1}` },
				signal: stop.signal,
			});
			if (res.ok) setHead((await res.text()).slice(0, HEAD_BYTES));
		})().catch(() => undefined);
		return () => stop.abort();
	}, [a.id, on]);
	return head;
}

/** 附件的样子：图片是图，日志和代码是开头几行，别的是一张带类型图标的纸 */
export function FilePic({
	file: a,
	className = "",
}: {
	file: Attachment;
	className?: string;
}): ReactNode {
	const head = useHead(a);
	return (
		<span
			aria-hidden
			className={`relative block overflow-hidden bg-inset ${className}`}
		>
			{a.mime.startsWith("image/") && a.mime !== "image/svg+xml" ? (
				<img
					src={attachmentContentUrl(a.id, true)}
					alt=""
					className="size-full object-cover object-top"
				/>
			) : head ? (
				<span className="absolute inset-0 overflow-hidden whitespace-pre p-2 font-mono text-[8.5px] text-muted leading-[1.55]">
					{head}
				</span>
			) : (
				<span className="grid size-full place-items-center">
					<span className="grid aspect-3/4 h-[74%] place-items-center rounded-sm bg-panel shadow-md">
						<FileTypeIcon name={a.name} mime={a.mime} size={26} />
					</span>
				</span>
			)}
		</span>
	);
}

/** 缩略图、名字、大小和日期 */
export function FileArt({ file: a }: { file: Attachment }): ReactNode {
	return (
		<FileCard name={a.name} mime={a.mime} size={a.size} at={a.createdAt}>
			<FilePic
				file={a}
				className="h-[72px] w-[104px] shrink-0 rounded-md bg-panel! shadow-[0_0_0_1px_var(--line)]"
			/>
		</FileCard>
	);
}

/** 一个文件；不给缩略图时画它的类型图标 */
export function FileCard({
	name,
	mime,
	size,
	at,
	children,
}: {
	name: string;
	mime?: string;
	size: number;
	at: number;
	children?: ReactNode;
}): ReactNode {
	return (
		<div className="flex items-center gap-3 rounded-lg bg-inset p-2.5">
			{children ?? (
				<span className="grid size-12 shrink-0 place-items-center rounded-md bg-panel shadow-[0_0_0_1px_var(--line)]">
					<FileTypeIcon name={name} mime={mime} size={24} />
				</span>
			)}
			<div className="min-w-0 flex-1">
				<p className="line-clamp-2 break-all font-semibold text-[15px] text-fg leading-snug">
					{name}
				</p>
				<p className="mt-1 flex items-center gap-1.5 text-muted text-xs tabular-nums">
					{children && <FileTypeIcon name={name} mime={mime} size={14} />}
					{formatBytes(size)}
					<span className="text-faint">·</span>
					{formatDateTime(at)}
				</p>
			</div>
		</div>
	);
}
