/**
 * 会话附属文件的留存（`GET threads/{id}/session-files`）：`local://` 文件、大输出全文、旁问记录只写在 orb 磁盘上，每轮结束后
 * Oryn 存一份。
 * - `SessionFilesRow`：信息面板里的一行，还没存好时说明原因；
 * - `SessionFilesNote`：环境丢失横幅里说明这些文件还在不在。
 */
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { type ReactNode, useEffect, useRef } from "react";
import { useTranslation } from "react-i18next";
import { api, unwrap } from "../../api/client";
import { formatBytes } from "../../lib/format";
import { useThread } from "../../state/stores";
import { InfoRow, InfoTag, InfoTags, useInfoLayer } from "./info-parts";
import { useOrbOf } from "./ThreadHeader";

const key = (threadId: string) =>
	["threads", threadId, "session-files"] as const;

/** 存好、没存好都会推送一次 orb；回合开始与结束时也重取（「正在保存」不推送）。 */
function useSessionFiles(threadId: string) {
	const qc = useQueryClient();
	const orb = useOrbOf(threadId);
	const state = useThread(threadId, (s) => s.thread?.state);
	const seen = useRef({ orb, state });
	useEffect(() => {
		if (seen.current.orb === orb && seen.current.state === state) return;
		seen.current = { orb, state };
		void qc.invalidateQueries({ queryKey: key(threadId), exact: true });
	}, [orb, state, qc, threadId]);
	return useQuery({
		queryKey: key(threadId),
		queryFn: () =>
			unwrap(
				api.GET("/api/v1/threads/{id}/session-files", {
					params: { path: { id: threadId } },
				}),
			),
		staleTime: 60_000,
		// 没有变化的一轮存完不推送：正在保存时稍后再看一次
		refetchInterval: (q) => (q.state.data?.pending === "saving" ? 3000 : false),
	}).data;
}

/** `<会话>/local/a.md` 在对话里写作 `local://a.md`；其余照存下的路径写。 */
function savedFileName(path: string): string {
	const local = path.split("/local/");
	return local.length > 1
		? `local://${local.slice(1).join("/local/")}`
		: path.split("/").slice(1).join("/") || path;
}

export function SessionFilesRow({ threadId }: { threadId: string }): ReactNode {
	const { t } = useTranslation();
	const { expanded, onToggle } = useInfoLayer("sessionFiles");
	const data = useSessionFiles(threadId);
	if (!data || (data.files === 0 && !data.pending)) return null;
	const { pending } = data;
	const failed = pending !== undefined && pending !== "saving";
	const missing = data.missing ?? 0;
	return (
		<InfoRow
			icon="fileText"
			title={t("sessionFiles.row")}
			testId="session-files-row"
			expanded={expanded}
			onToggle={onToggle}
			brief={
				failed || missing > 0 ? (
					<InfoTag tone="warn">
						{failed
							? t("sessionFiles.unsaved")
							: t("sessionFiles.missing", { count: missing })}
					</InfoTag>
				) : (
					data.files || undefined
				)
			}
			status={
				<InfoTags
					meta={
						pending === "saving"
							? t("sessionFiles.saving")
							: failed
								? undefined
								: t("sessionFiles.count", {
										count: data.files,
										size: formatBytes(data.bytes),
									})
					}
					tags={
						failed || missing > 0
							? [
									{
										key: "pending",
										node: (
											<InfoTag tone="warn">
												{failed
													? t("sessionFiles.unsaved")
													: t("sessionFiles.missing", { count: missing })}
											</InfoTag>
										),
									},
								]
							: []
					}
				/>
			}
		>
			<div className="flex flex-col gap-1 px-3.5 pb-3 text-muted text-xs">
				{failed && (
					<p className="m-0 text-warn">{t(`sessionFiles.why.${pending}`)}</p>
				)}
				{missing > 0 && (
					<div className="text-warn" data-testid="session-files-missing">
						{t("sessionFiles.missingWhy", { count: missing })}
						<ul className="m-0 mt-1 max-h-40 list-none overflow-auto p-0">
							{data.missingPaths?.map((p) => (
								<li key={p} className="break-all font-mono">
									{savedFileName(p)}
								</li>
							))}
						</ul>
					</div>
				)}
				<p className="m-0">{t("sessionFiles.hint")}</p>
				{failed && data.files > 0 && missing === 0 && (
					<p className="m-0">
						{t("sessionFiles.already", {
							count: data.files,
							size: formatBytes(data.bytes),
						})}
					</p>
				)}
			</div>
		</InfoRow>
	);
}

export function SessionFilesNote({
	threadId,
}: {
	threadId: string;
}): ReactNode {
	const { t } = useTranslation();
	const data = useSessionFiles(threadId);
	if (!data || (data.files === 0 && !data.pending)) return null;
	const missing = data.missing ?? 0;
	return (
		<div className="mt-1">
			{data.files > missing &&
				t("sessionFiles.lostKept", { count: data.files - missing })}
			{missing > 0 && <> {t("sessionFiles.lostMissing", { count: missing })}</>}
			{data.pending && data.pending !== "saving" && (
				<> {t("sessionFiles.lostUnsaved")}</>
			)}
		</div>
	);
}
