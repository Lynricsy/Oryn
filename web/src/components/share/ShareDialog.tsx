/**
 * 线程分享对话框，分两栏（M52 S1）：
 * - 「给自己的设备」：私有链接 `/t/<id>`（登录后才能看）的系统分享、复制与二维码；
 * - 「给别人看」：公开分享（M5 计划 5.3）：已有链接（分享 / 复制 / 打开 / 两步撤销）+ 新建（快照 / 实时）。
 *   协调对话不能公开分享，只显示第一栏。
 * 密钥缺省遮住，点一次就建好。选「仍要公开原文」时先在最前面列出找到的密钥（`RevealFindings`），
 * 确认后带 `ackToken` 重发；改了选项或期间又出现新的密钥，都要重新看过。新链接出现在列表顶部并尝试自动复制：
 * 只有剪贴板写入成功才说「已复制」，失败时保留完整链接供手动复制。
 * 每条已有链接下面是密钥检查情况（`ShareProtection`）：公开内容由服务端遮挡，这里只报告。
 */
import { useQueryClient } from "@tanstack/react-query";
import { type ReactNode, useRef, useState } from "react";
import { useTranslation } from "react-i18next";
import {
	type ShareMode,
	type ShareScan,
	shareQk,
	type ThreadShare,
	useCreateShare,
	useRevokeShare,
	useThreadShares,
} from "../../api/share-queries";
import { copyToClipboard } from "../../lib/clipboard";
import { copyWithToast } from "../../lib/context-menu/selection-groups";
import { anchorOf, openShareSheet } from "../../lib/share-sheet";
import { parseTitleCard } from "../../lib/title";
import { useThread } from "../../state/stores";
import { CopyButton } from "../ui/CopyButton";
import { Icon } from "../ui/icons";
import { ManualCopy } from "../ui/ManualCopy";
import { Button, Dialog, ErrorText, IconButton } from "../ui/primitives";
import { QrCode } from "../ui/QrCode";
import { EmptyLine, LoadError, Skeleton } from "../ui/QueryState";
import { ChoiceCard } from "./ChoiceCard";
import { ConfirmButton } from "./ConfirmButton";
import { locateFinding } from "./locate-finding";
import { mergeScan, RevealFindings } from "./RevealFindings";
import { ShareProtection } from "./ShareProtection";
import { ShareModeBadge, shortShareUrl } from "./share-url";

/** 刚创建的链接及其自动复制的结果（pending = 剪贴板写入还没落定）。 */
interface Fresh {
	id: string;
	copy: "pending" | "copied" | "failed";
}

function ShareRow({
	share,
	fresh,
	title,
	onClose,
	onUseSnapshot,
}: {
	share: ThreadShare;
	fresh: Fresh["copy"] | null;
	/** 线程标题（已去掉标题卡前缀），交给系统分享面板 */
	title: string;
	onClose: () => void;
	onUseSnapshot: () => void;
}): ReactNode {
	const { t } = useTranslation();
	const revoke = useRevokeShare();
	return (
		<li className="flex flex-col gap-1 py-2">
			<div className="flex min-w-0 items-center gap-2">
				{/* 窄屏放不下时 URL 折到徽标下一行，不把两者都挤成省略号 */}
				<span className="flex min-w-0 flex-1 flex-wrap items-center gap-x-2 gap-y-0.5">
					<ShareModeBadge mode={share.mode} createdAt={share.createdAt} />
					<span
						className={`min-w-0 max-w-full truncate font-mono text-xs ${fresh !== null ? "text-fg" : "text-muted"}`}
						title={share.url}
					>
						{shortShareUrl(share.url)}
					</span>
				</span>
				<IconButton
					icon="systemShare"
					box="xs"
					label={t("shareSheet.shareLink")}
					data-testid="share-row-system"
					onClick={(e) =>
						void openShareSheet({
							title: title || undefined,
							url: share.url,
							anchor: anchorOf(e.currentTarget),
						})
					}
				/>
				<CopyButton text={share.url} ariaLabel={t("share.page.copyLink")} />
				<a
					href={share.url}
					target="_blank"
					rel="noopener"
					aria-label={t("share.dialog.open")}
					title={t("share.dialog.open")}
					className="inline-grid h-6 w-6 shrink-0 place-items-center rounded-sm text-faint transition-colors duration-150 hover:bg-hover hover:text-fg"
				>
					<Icon name="external" size={14} aria-hidden />
				</a>
				<ConfirmButton
					label={t("share.dialog.revoke")}
					confirmLabel={t("share.dialog.revokeConfirm")}
					disabled={revoke.isPending}
					onConfirm={() => revoke.mutate(share.id)}
				/>
			</div>
			{fresh !== null && (
				<p
					role="status"
					className="flex items-center gap-1 text-ok-ink text-xs"
				>
					<Icon name="check" size={12} aria-hidden />
					{fresh === "copied"
						? t("share.dialog.createdCopied")
						: t("share.dialog.created")}
				</p>
			)}
			{fresh === "failed" && (
				<ManualCopy
					text={share.url}
					label={t("publish.urlLabel")}
					message={t("publish.copyFailed")}
				/>
			)}
			<ShareProtection
				share={share}
				onLocate={(it) => locateFinding(share.threadId, it, onClose)}
				onUseSnapshot={onUseSnapshot}
			/>
			<ErrorText error={revoke.error} />
		</li>
	);
}

export function ShareDialog({
	threadId,
	onClose,
}: {
	threadId: string;
	onClose: () => void;
}): ReactNode {
	const { t } = useTranslation();
	const qc = useQueryClient();
	const shares = useThreadShares(threadId);
	const create = useCreateShare(threadId);
	const [mode, setMode] = useState<ShareMode>("snapshot");
	const [scan, setScan] = useState<ShareScan | null>(null);
	const [reveal, setReveal] = useState(false);
	const [ackToken, setAckToken] = useState<string>();
	const [fresh, setFresh] = useState<Fresh | null>(null);
	const [qr, setQr] = useState(false);
	const thread = useThread(threadId, (s) => s.thread);
	// 协调对话（全局助手、Bot、Space）不能公开分享：只留「给自己的设备」
	const publicShare = (thread?.kind ?? "work") === "work";
	const title = parseTitleCard(thread?.title ?? "").text;
	const privateUrl = `${location.origin}/t/${threadId}`;
	const list = shares.data?.shares ?? [];

	// 改了选项，看过的名单就不算数：正在路上的那次结果也不收
	const asked = useRef(0);
	const recheck = () => {
		asked.current++;
		setScan(null);
		setAckToken(undefined);
	};
	const choose = (v: boolean) => {
		setReveal(v);
		recheck();
	};
	const pickMode = (v: ShareMode) => {
		setMode(v);
		recheck();
	};

	const submit = async () => {
		const turn = asked.current;
		const r = await create.mutateAsync({
			mode,
			reveal,
			ackToken: reveal ? ackToken : undefined,
		});
		if (r.kind === "findings") {
			if (turn !== asked.current) return;
			setScan(mergeScan(ackToken ? scan : null, r.scan));
			setAckToken(r.ackToken);
			return;
		}
		choose(false);
		const id = r.share.id;
		setFresh({ id, copy: "pending" });
		// 新链接立即放到列表顶部（随后的重新拉取按创建时间倒序，结果一致）
		qc.setQueryData(
			shareQk.thread(threadId),
			(old: { shares: ThreadShare[] } | undefined) => ({
				shares: [
					r.share,
					...(old?.shares ?? []).filter((s) => s.id !== r.share.id),
				],
			}),
		);
		const copied = await copyToClipboard(r.share.url);
		setFresh((f) =>
			f?.id === id ? { id, copy: copied ? "copied" : "failed" } : f,
		);
	};

	return (
		<Dialog
			open
			onClose={onClose}
			title={t("share.dialog.title")}
			footer={
				<>
					<Button onClick={onClose}>{t("common.close")}</Button>
					{publicShare && (
						<Button
							variant="primary"
							icon="share"
							busy={create.isPending}
							disabled={scan !== null}
							onClick={() => void submit().catch(() => {})}
						>
							{t("share.dialog.create")}
						</Button>
					)}
				</>
			}
		>
			<div className="flex flex-col gap-4">
				{publicShare && scan && (
					<RevealFindings
						source={{
							kind: "thread",
							threadId,
							onLocate: (f) => locateFinding(threadId, f, onClose),
						}}
						scan={scan}
						pending={create.isPending}
						onKeep={() => choose(false)}
						onReveal={() => void submit().catch(() => {})}
					/>
				)}
				<section
					aria-label={t("shareSheet.forDevices")}
					className="flex flex-col gap-2"
					data-testid="share-for-devices"
				>
					<h3 className="font-medium text-muted text-xs">
						{t("shareSheet.forDevices")}
					</h3>
					<div className="flex flex-wrap gap-2">
						<Button
							icon="systemShare"
							data-testid="share-private-system"
							onClick={(e) =>
								void openShareSheet({
									title: title || undefined,
									url: privateUrl,
									anchor: anchorOf(e.currentTarget),
								})
							}
						>
							{t("shareSheet.action")}
						</Button>
						<Button
							icon="copy"
							data-testid="share-private-copy"
							onClick={() => void copyWithToast(privateUrl)}
						>
							{t("shareSheet.copyLink")}
						</Button>
						<Button
							icon="qr"
							data-testid="share-private-qr"
							aria-expanded={qr}
							onClick={() => setQr((v) => !v)}
						>
							{qr ? t("shareSheet.hideQr") : t("shareSheet.qr")}
						</Button>
					</div>
					{qr && (
						<div className="flex items-center gap-3">
							<QrCode
								text={privateUrl}
								label={t("shareSheet.qrLabel")}
								testId="share-private-qr-code"
							/>
							<p className="text-faint text-xs">{t("shareSheet.qrHint")}</p>
						</div>
					)}
					<p className="text-faint text-xs">{t("shareSheet.forDevicesHint")}</p>
				</section>
				{publicShare && (
					<>
						<h3 className="-mb-2 border-border border-t pt-3 font-medium text-fg text-sm">
							{t("shareSheet.forOthers")}
						</h3>
						<section aria-label={t("share.dialog.existing")}>
							<h3 className="mb-1 font-medium text-muted text-xs">
								{t("share.dialog.existing")}
							</h3>
							{shares.isPending && <Skeleton variant="rows" count={2} />}
							<LoadError query={shares} />
							{shares.isSuccess && list.length === 0 && (
								<EmptyLine>{t("share.dialog.none")}</EmptyLine>
							)}
							{list.length > 0 && (
								<ul className="divide-y divide-border">
									{list.map((s) => (
										<ShareRow
											key={s.id}
											share={s}
											fresh={s.id === fresh?.id ? fresh.copy : null}
											title={title}
											onClose={onClose}
											onUseSnapshot={() => pickMode("snapshot")}
										/>
									))}
								</ul>
							)}
						</section>
						<section className="flex flex-col gap-2">
							<h3 className="font-medium text-muted text-xs">
								{t("share.dialog.newTitle")}
							</h3>
							<div className="grid gap-2 sm:grid-cols-2">
								{(["snapshot", "live"] as const).map((v) => (
									<ChoiceCard
										key={v}
										name="share-mode"
										checked={mode === v}
										onSelect={() => pickMode(v)}
										icon={v === "snapshot" ? "camera" : "broadcast"}
										label={t(`share.mode.${v}`)}
										hint={t(`share.dialog.${v}Hint`)}
									/>
								))}
							</div>
							<fieldset
								aria-label={t("share.reveal.label")}
								className="grid gap-2 sm:grid-cols-2"
							>
								{[false, true].map((v) => (
									<ChoiceCard
										key={String(v)}
										name="share-reveal"
										checked={reveal === v}
										onSelect={() => choose(v)}
										icon={v ? "eye" : "shield"}
										label={t(v ? "share.reveal.on" : "share.reveal.off")}
										hint={t(v ? "share.reveal.onHint" : "share.reveal.offHint")}
									/>
								))}
							</fieldset>
							<p
								className="text-faint text-xs"
								data-testid="share-identity-hint"
							>
								{t("share.identityHint")}
							</p>
							<p className="text-faint text-xs">{t("share.dialog.scope")}</p>
						</section>
						<ErrorText error={create.error} />
					</>
				)}
			</div>
		</Dialog>
	);
}
