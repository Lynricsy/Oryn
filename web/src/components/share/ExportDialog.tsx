/**
 * 导出对话（T22）：选格式与范围后下载文件。
 * 服务端扫描到疑似密钥时回 409：列出命中，用户勾选后带上这次的 `scanToken` 重发。再次 409 说明内容已变化，
 * 换成最新的扫描结果并等用户重新确认，绝不自动重试。指纹只存在组件状态里：改选项、关对话框都会丢弃。
 * 单次下载里分享的「快照 / 实时」没有区别，所以范围只按起始提问选。
 */
import { type ReactNode, useEffect, useMemo, useRef, useState } from "react";
import { useTranslation } from "react-i18next";
import { downloadBlob } from "../../lib/artifacts/download";
import {
	exportThread,
	isThreadExportConflict,
	type ThreadExportConflict,
} from "../../lib/thread-export";
import { useThread } from "../../state/stores";
import { showToast } from "../../state/toasts";
import { snapshotBranch } from "../../state/transcript";
import { isRecord } from "../../tool-render/util";
import { textOfContent } from "../transcript/MessageView";
import { Callout } from "../ui/data";
import { Button, Dialog, ErrorText, Select, Spinner } from "../ui/primitives";
import { ChoiceCard } from "./ChoiceCard";
import { locateFinding } from "./locate-finding";
import { ScanFindings } from "./ScanFindings";

const FORMATS = ["md", "json", "html"] as const;
type Format = (typeof FORMATS)[number];

interface Pending {
	conflict: ThreadExportConflict;
	/** 确认之后又遇到的 409：内容在两次请求之间变了 */
	changed: boolean;
}

/** 当前分支上已加载的用户提问，新 → 旧。 */
function usePrompts(threadId: string): { seq: number; text: string }[] {
	const entries = useThread(threadId, (s) => s.entries);
	const leaf = useThread(
		threadId,
		(s) => s.leafEntryId ?? s.thread?.leafEntryId,
	);
	return useMemo(
		() =>
			snapshotBranch(entries, leaf)
				.flat()
				.flatMap((e) => {
					const message =
						e.type === "message" && isRecord(e.payload)
							? e.payload.message
							: undefined;
					return isRecord(message) && message.role === "user"
						? [
								{
									seq: e.seq,
									text: textOfContent(message.content)
										.slice(0, 200)
										.replace(/\s+/g, " ")
										.trim(),
								},
							]
						: [];
				})
				.reverse(),
		[entries, leaf],
	);
}

export function ExportDialog({
	threadId,
	onClose,
}: {
	threadId: string;
	onClose: () => void;
}): ReactNode {
	const { t } = useTranslation();
	const prompts = usePrompts(threadId);
	const partial = useThread(threadId, (s) => s.windowStart > 0);
	const [format, setFormat] = useState<Format>("md");
	/** 起始提问的序号；null 为整段对话 */
	const [from, setFrom] = useState<number | null>(null);
	const [pending, setPending] = useState<Pending | null>(null);
	const [ack, setAck] = useState(false);
	const [busy, setBusy] = useState(false);
	const [error, setError] = useState<unknown>(null);
	const request = useRef<AbortController | null>(null);
	useEffect(() => () => request.current?.abort(), []);

	// 指纹绑定格式与范围，改了选项就要重新扫描
	const discard = () => {
		setPending(null);
		setAck(false);
		setError(null);
	};
	const cancel = () => {
		request.current?.abort();
		request.current = null;
		setBusy(false);
	};

	const submit = async () => {
		if (request.current) return;
		const controller = new AbortController();
		request.current = controller;
		setBusy(true);
		setError(null);
		const options = {
			format,
			...(from !== null && { after: from - 1 }),
		};
		try {
			const file = await exportThread(
				threadId,
				pending
					? {
							...options,
							acknowledgeFindings: true,
							ackToken: pending.conflict.scanToken,
						}
					: options,
				controller.signal,
			);
			if (controller.signal.aborted) return;
			downloadBlob(file.blob, file.filename);
			showToast({ text: t("threadExport.done", { name: file.filename }) });
			onClose();
		} catch (e) {
			if (controller.signal.aborted) return;
			if (isThreadExportConflict(e)) {
				setPending({ conflict: e.body, changed: pending !== null });
				setAck(false);
			} else setError(e);
		} finally {
			if (request.current === controller) {
				request.current = null;
				setBusy(false);
			}
		}
	};

	const scan = pending?.conflict.scan;
	const hasFindings = scan !== undefined && scan.findings.length > 0;
	return (
		<Dialog
			open
			onClose={onClose}
			title={t("threadExport.title")}
			footer={
				<>
					{busy ? (
						<Button onClick={cancel}>{t("common.cancel")}</Button>
					) : (
						<Button onClick={onClose}>{t("common.close")}</Button>
					)}
					<Button
						variant="primary"
						icon="download"
						busy={busy}
						disabled={hasFindings && !ack}
						onClick={() => void submit()}
					>
						{hasFindings
							? t("threadExport.submitAnyway")
							: pending
								? t("threadExport.submitLatest")
								: t("threadExport.submit")}
					</Button>
				</>
			}
		>
			<div className="flex flex-col gap-4">
				<section
					aria-label={t("threadExport.format")}
					className="flex flex-col gap-2"
				>
					<h3 className="font-medium text-muted text-xs">
						{t("threadExport.format")}
					</h3>
					<div className="grid gap-2 sm:grid-cols-3">
						{FORMATS.map((v) => (
							<ChoiceCard
								key={v}
								name="export-format"
								checked={format === v}
								disabled={busy}
								onSelect={() => {
									setFormat(v);
									discard();
								}}
								label={t(`threadExport.formats.${v}`)}
								hint={t(`threadExport.formatHint.${v}`)}
							/>
						))}
					</div>
					{format === "json" && (
						<p className="text-muted text-xs">
							{t("threadExport.jsonWarning")}
						</p>
					)}
				</section>
				<section
					aria-label={t("threadExport.range")}
					className="flex flex-col gap-2"
				>
					<h3 className="font-medium text-muted text-xs">
						{t("threadExport.range")}
					</h3>
					<div className="grid gap-2 sm:grid-cols-2">
						<ChoiceCard
							name="export-range"
							checked={from === null}
							disabled={busy}
							onSelect={() => {
								setFrom(null);
								discard();
							}}
							label={t("threadExport.all")}
							hint={t("threadExport.allHint")}
						/>
						<ChoiceCard
							name="export-range"
							checked={from !== null}
							disabled={busy || prompts.length === 0}
							onSelect={() => {
								setFrom(prompts[0]?.seq ?? null);
								discard();
							}}
							label={t("threadExport.from")}
							hint={t("threadExport.fromHint")}
						/>
					</div>
					{from !== null && (
						<>
							<Select
								aria-label={t("threadExport.fromLabel")}
								disabled={busy}
								value={String(from)}
								options={prompts.map((p) => ({
									value: String(p.seq),
									label: p.text || t("threadExport.imageOnly"),
								}))}
								onChange={(v) => {
									setFrom(Number(v));
									discard();
								}}
							/>
							{partial && (
								<p className="text-faint text-xs">
									{t("threadExport.loadedOnly")}
								</p>
							)}
						</>
					)}
					<p className="text-faint text-xs">{t("threadExport.scope")}</p>
				</section>
				{pending?.changed && (
					<Callout tone="warn" role="alert" title={t("threadExport.changed")}>
						{t("threadExport.changedHint")}
					</Callout>
				)}
				{pending && scan && (
					<div className="flex flex-col gap-2">
						{hasFindings ? (
							<ScanFindings
								source={{
									kind: "thread",
									threadId,
									onLocate: (f) => locateFinding(threadId, f, onClose),
								}}
								scan={scan}
								ack={ack}
								onAck={setAck}
								hint={t("threadExport.findingsHint")}
								ackLabel={t("threadExport.ack")}
							/>
						) : (
							<p className="text-sm">{t("threadExport.clean")}</p>
						)}
						<p className="text-faint text-xs tabular-nums">
							{t("threadExport.until", { seq: pending.conflict.untilSeq })}
						</p>
					</div>
				)}
				{busy && (
					<p className="flex items-center gap-2 text-muted text-sm">
						<Spinner />
						{t("threadExport.preparing")}
					</p>
				)}
				<ErrorText error={error} />
			</div>
		</Dialog>
	);
}
