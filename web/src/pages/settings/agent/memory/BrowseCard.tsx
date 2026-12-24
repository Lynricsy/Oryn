/**
 * 「浏览」分组（R19）：选项目，按更新时间倒序分页列出 document；关键词召回搜索（含全局记忆）；
 * 删除单个 document，或按线程遗忘（删除该线程写入的全部 document）。破坏性操作两步确认。
 */
import { type ReactNode, useEffect, useState } from "react";
import { useTranslation } from "react-i18next";
import { Link } from "react-router";
import {
	type MemoryDocument,
	type MemorySearchHit,
	useDeleteMemoryDocument,
	useForgetMemoryThread,
	useMemoryDocuments,
	useMemoryPaused,
	useMemoryProjects,
	useMemorySearch,
} from "../../../../api/memory-queries";
import { EmptyPanel } from "../../../../components/settings/agent-config-ui";
import { ConfirmButton } from "../../../../components/share/ConfirmButton";
import { Badge, Callout } from "../../../../components/ui/data";
import {
	Button,
	Select,
	Spinner,
	TextInput,
} from "../../../../components/ui/primitives";
import { Group, GroupList } from "../../../../components/ui/workbench";
import { formatRelative } from "../../../../lib/format";
import { parseTitleCard } from "../../../../lib/title";
import { MemoryError } from "./errors";
import { ItemMeta, ItemRow, Pager } from "./rows";
import { secToMs } from "./shared";

const PAGE = 20;

export function BrowseCard(): ReactNode {
	const { t } = useTranslation();
	const projects = useMemoryProjects();
	const paused = useMemoryPaused();
	const items = projects.data?.items ?? [];
	const [projectId, setProjectId] = useState<string>("");
	const [offset, setOffset] = useState(0);
	const [draft, setDraft] = useState("");
	const [query, setQuery] = useState("");
	// 项目列表到了之后默认选第一个
	useEffect(() => {
		if (!projectId && items[0]) setProjectId(items[0].projectId);
	}, [projectId, items]);

	return (
		<Group title={t("memoryPage.browse.title")}>
			{projects.data && (
				<MemoryError step="loadProjects" error={projects.error} />
			)}
			{projects.isPending ? (
				<Spinner />
			) : projects.isLoadingError ? (
				<MemoryError step="loadProjects" error={projects.error} />
			) : items.length === 0 ? (
				<EmptyPanel>{t("memoryPage.projects.empty")}</EmptyPanel>
			) : (
				<>
					{paused && (
						<Callout tone="warn">{t("memoryPage.paused.browse")}</Callout>
					)}
					<div className="flex flex-wrap gap-2">
						<Select
							aria-label={t("memoryPage.browse.project")}
							value={projectId}
							className="w-full sm:w-56"
							options={items.map((p) => ({
								value: p.projectId,
								label: p.name,
							}))}
							onChange={(v) => {
								setProjectId(v);
								setOffset(0);
							}}
						/>
						<form
							className="flex min-w-0 flex-1 basis-60 gap-2"
							onSubmit={(e) => {
								e.preventDefault();
								setQuery(draft.trim());
							}}
						>
							<TextInput
								value={draft}
								onChange={(e) => setDraft(e.target.value)}
								maxLength={800}
								placeholder={t("memoryPage.browse.searchPlaceholder")}
								aria-label={t("memoryPage.browse.search")}
								className="min-w-0 flex-1"
							/>
							<Button type="submit" icon="search" disabled={!draft.trim()}>
								{t("memoryPage.browse.search")}
							</Button>
						</form>
					</div>
					{query && projectId ? (
						<SearchResults
							q={query}
							projectId={projectId}
							onClear={() => {
								setQuery("");
								setDraft("");
							}}
						/>
					) : projectId ? (
						<DocumentPage
							projectId={projectId}
							offset={offset}
							setOffset={setOffset}
						/>
					) : null}
				</>
			)}
		</Group>
	);
}

function SearchResults({
	q,
	projectId,
	onClear,
}: {
	q: string;
	projectId: string;
	onClear: () => void;
}): ReactNode {
	const { t } = useTranslation();
	const s = useMemorySearch(q, projectId);
	const hits = s.data?.items ?? [];
	return (
		<>
			<div className="flex items-center justify-between gap-2 px-1.5">
				<span className="min-w-0 truncate text-muted text-xs">
					{t("memoryPage.browse.resultsFor", { q })}
				</span>
				<Button size="sm" variant="ghost" onClick={onClear}>
					{t("memoryPage.browse.clearSearch")}
				</Button>
			</div>
			{s.isPending ? (
				<Spinner />
			) : s.error ? (
				<MemoryError step="search" error={s.error} />
			) : hits.length === 0 ? (
				<EmptyPanel>{t("memoryPage.browse.noHits")}</EmptyPanel>
			) : (
				<GroupList>
					{hits.map((h, i) => (
						// biome-ignore lint/suspicious/noArrayIndexKey: 召回结果没有稳定标识（同一 document 可命中多条），只读列表顺序不变
						<HitRow key={`${h.documentId ?? ""}-${i}`} hit={h} />
					))}
				</GroupList>
			)}
		</>
	);
}

function HitRow({ hit }: { hit: MemorySearchHit }): ReactNode {
	const { t } = useTranslation();
	return (
		<ItemRow>
			<p className="whitespace-pre-wrap break-words text-fg text-sm">
				{hit.text}
			</p>
			<ItemMeta>
				{hit.global && (
					<Badge icon="globe">{t("memoryPage.browse.global")}</Badge>
				)}
				{hit.type && <Badge>{hit.type}</Badge>}
				{hit.mentionedAt && <span>{hit.mentionedAt}</span>}
			</ItemMeta>
		</ItemRow>
	);
}

function DocumentPage({
	projectId,
	offset,
	setOffset,
}: {
	projectId: string;
	offset: number;
	setOffset: (n: number) => void;
}): ReactNode {
	const { t } = useTranslation();
	const q = useMemoryDocuments({ projectId }, offset, PAGE);
	const forget = useForgetMemoryThread();
	const paused = useMemoryPaused();
	const docs = q.data?.items ?? [];
	if (q.isPending) return <Spinner />;
	if (q.error) return <MemoryError step="loadDocuments" error={q.error} />;
	return (
		<>
			{forget.data && (
				<Callout tone={forget.data.pending > 0 ? "warn" : "ok"} role="status">
					{paused
						? t("memoryPage.paused.forgotten", { n: forget.data.pending })
						: t("memoryPage.browse.forgotten", { n: forget.data.deleted })}
					{!paused &&
						forget.data.pending > 0 &&
						` ${t("memoryPage.browse.forgetPending", { n: forget.data.pending })}`}
				</Callout>
			)}
			<MemoryError step="forget" error={forget.error} />
			{docs.length === 0 ? (
				<EmptyPanel>
					{offset === 0
						? t("memoryPage.browse.empty")
						: t("memoryPage.browse.pageEmpty")}
				</EmptyPanel>
			) : (
				<GroupList>
					{docs.map((d) => (
						<DocumentRow
							key={d.id}
							doc={d}
							forgetting={forget.isPending}
							onForget={(threadId) => forget.mutate(threadId)}
						/>
					))}
				</GroupList>
			)}
			<Pager
				offset={offset}
				page={PAGE}
				hasMore={q.data?.hasMore}
				shown={docs.length}
				onOffset={setOffset}
			/>
		</>
	);
}

function DocumentRow({
	doc,
	forgetting,
	onForget,
}: {
	doc: MemoryDocument;
	forgetting: boolean;
	onForget: (threadId: string) => void;
}): ReactNode {
	const { t } = useTranslation();
	const del = useDeleteMemoryDocument();
	const threadId = doc.threadId;
	return (
		<ItemRow data-document={doc.id}>
			{doc.preview && (
				<p className="line-clamp-3 whitespace-pre-wrap break-words text-fg text-sm">
					{doc.preview}
				</p>
			)}
			<ItemMeta
				actions={
					<>
						{threadId && (
							<ConfirmButton
								label={t("memoryPage.browse.forget")}
								confirmLabel={t("memoryPage.browse.forgetConfirm")}
								disabled={forgetting}
								onConfirm={() => onForget(threadId)}
							/>
						)}
						<ConfirmButton
							label={t("common.delete")}
							confirmLabel={t("memoryPage.browse.deleteConfirm")}
							disabled={del.isPending}
							onConfirm={() => del.mutate(doc.id)}
						/>
					</>
				}
			>
				{threadId && (
					<Link
						to={`/t/${threadId}`}
						className="min-w-0 max-w-full truncate hover:text-fg hover:underline"
						title={doc.threadTitle}
					>
						{doc.threadTitle
							? parseTitleCard(doc.threadTitle).text || t("thread.untitled")
							: t("memoryPage.browse.thread")}
					</Link>
				)}
				<span>
					{t("memoryPage.browse.updated", {
						when: formatRelative(secToMs(doc.updatedAt)),
					})}
				</span>
				<code className="min-w-0 max-w-full truncate font-mono" title={doc.id}>
					{doc.id}
				</code>
			</ItemMeta>
			<MemoryError step="deleteDocument" error={del.error} />
		</ItemRow>
	);
}
