/**
 * 一个公开分享的密钥检查情况（分享对话框与设置 → 分享共用）。三件事分开写，互不替代：
 * 现在的内容里遮住了几处、以前有没有以明文公开过、有没有访问记录。没有记录只写「无法确认」，不说成没人看过；
 * 认不出旧密钥的内容写明「只按现有密钥检查过」，不显示成已全部检查。
 */
import { type ReactNode, useState } from "react";
import { useTranslation } from "react-i18next";
import {
	type ShareProtectionItem,
	type ThreadShare,
	useRemaskShare,
	useRevealShare,
	useShareProtection,
} from "../../api/share-queries";
import { formatRelative } from "../../lib/format";
import { Badge, Callout } from "../ui/data";
import { Button, ErrorText } from "../ui/primitives";
import { LoadError, Skeleton } from "../ui/QueryState";
import { ScanFindings } from "./ScanFindings";

function Item({
	item,
	onLocate,
}: {
	item: ShareProtectionItem;
	onLocate?: (item: ShareProtectionItem) => boolean | Promise<boolean>;
}): ReactNode {
	const { t } = useTranslation();
	const [missing, setMissing] = useState(false);
	const where =
		item.seq > 0
			? t("share.findings.where", { seq: item.seq })
			: item.entryId === "__title__"
				? t("share.findings.inTitle")
				: t("share.findings.inAttachment", { name: "" }).trim();
	return (
		<li className="flex items-center gap-2 px-3 py-1.5 text-xs">
			<Badge tone={item.exposed ? "err" : "neutral"}>
				{t(`share.protection.kind.${item.kind}`)}
			</Badge>
			<span className="flex min-w-0 flex-1 flex-wrap items-center gap-x-1.5 text-faint">
				{item.secretName && (
					<span className="min-w-0 truncate font-mono text-fg">
						{item.secretName}
					</span>
				)}
				<span className="tabular-nums" title={item.entryId}>
					{where}
				</span>
				{item.tool && <span className="font-mono">{item.tool}</span>}
				{item.exposed && (
					<span className="text-err-ink">
						{t("share.protection.itemExposed")}
					</span>
				)}
				{missing && <span>{t("share.findings.notShown")}</span>}
			</span>
			<span className="shrink-0 text-faint tabular-nums">
				{t("share.findings.count", { n: item.count })}
			</span>
			{onLocate && item.seq > 0 && (
				<Button
					size="sm"
					variant="ghost"
					icon="locate"
					title={t("share.findings.locateTitle")}
					onClick={() =>
						void Promise.resolve(onLocate(item)).then((ok) => setMissing(!ok))
					}
				>
					{t("share.findings.locate")}
				</Button>
			)}
		</li>
	);
}

/** 按原文公开了密钥的分享：写明访客看得到原文，可以改回遮住；升级后先遮住了的旧分享：说明原因，看过清单后恢复公开。 */
function Choice({
	share,
	onLocate,
}: {
	share: ThreadShare;
	onLocate?: (item: ShareProtectionItem) => boolean | Promise<boolean>;
}): ReactNode {
	const { t } = useTranslation();
	const reveal = useRevealShare(share.id);
	const remask = useRemaskShare(share.id);
	if (share.findings > 0)
		return (
			<>
				<Callout
					tone="warn"
					actions={
						<Button
							size="sm"
							pending={remask.isPending}
							onClick={() => remask.mutate()}
						>
							{t("share.reveal.remask")}
						</Button>
					}
				>
					{t("share.reveal.active", { n: share.findings })}
				</Callout>
				<ErrorText error={remask.error} />
			</>
		);
	const found = reveal.data?.kind === "findings" ? reveal.data : null;
	return (
		<>
			<Callout
				tone="warn"
				title={t("share.reveal.oldTitle")}
				actions={
					!found && (
						<Button
							size="sm"
							pending={reveal.isPending}
							onClick={() => reveal.mutate(undefined)}
						>
							{t("share.reveal.review")}
						</Button>
					)
				}
			>
				{t("share.reveal.old")}
			</Callout>
			{found && (
				<>
					<ScanFindings
						source={{
							kind: "thread",
							threadId: share.threadId,
							onLocate: onLocate
								? (f) =>
										onLocate({
											...f,
											kind: "format",
											exposed: false,
										})
								: () => false,
						}}
						scan={found.scan}
						title={t("share.reveal.title")}
						hint={t("share.reveal.hint")}
					/>
					<div className="flex justify-end gap-2">
						<Button size="sm" onClick={() => reveal.reset()}>
							{t("share.reveal.keep")}
						</Button>
						<Button
							size="sm"
							variant="danger"
							pending={reveal.isPending}
							onClick={() => reveal.mutate(found.ackToken)}
						>
							{t("share.reveal.confirm")}
						</Button>
					</div>
				</>
			)}
			<ErrorText error={reveal.error} />
		</>
	);
}

export function ShareProtection({
	share,
	onLocate,
	onUseSnapshot,
}: {
	share: ThreadShare;
	/** 定位到所在消息；缺省不显示定位按钮 */
	onLocate?: (item: ShareProtectionItem) => boolean | Promise<boolean>;
	/** 改用快照（实时分享且内容没法完整检查时提供）；撤销在同一行里 */
	onUseSnapshot?: () => void;
}): ReactNode {
	const { t } = useTranslation();
	const [open, setOpen] = useState(false);
	const p = share.protection;
	const report = useShareProtection(share.id, open);
	const partial = p.oldContent || p.lostKeys > 0;
	return (
		<section
			aria-label={t("share.protection.label")}
			className="flex flex-col gap-1.5 text-xs"
			data-testid="share-protection"
		>
			{p.paused && (
				<Callout tone="err" role="alert">
					{t("share.protection.paused", { reason: p.paused.reason })}
				</Callout>
			)}
			{(share.findings > 0 || p.needsConfirm) && (
				<Choice share={share} onLocate={onLocate} />
			)}
			{p.exposed > 0 && (
				<Callout tone="err" role="alert">
					{t("share.protection.exposed", { n: p.exposed })}
				</Callout>
			)}
			{(p.masked > 0 || share.findings === 0) && (
				<div className="flex flex-wrap items-center gap-x-2 text-muted">
					<span>
						{p.masked > 0
							? t("share.protection.masked", { n: p.masked })
							: t("share.protection.clean")}
					</span>
					{p.masked > 0 && (
						<Button
							size="sm"
							variant="ghost"
							aria-expanded={open}
							onClick={() => setOpen((v) => !v)}
						>
							{open ? t("share.protection.hide") : t("share.protection.show")}
						</Button>
					)}
				</div>
			)}
			{open && (
				<>
					{report.isPending && <Skeleton variant="text" />}
					<LoadError query={report} />
					{report.data && report.data.items.length > 0 && (
						<ul className="max-h-56 divide-y divide-border overflow-y-auto rounded-md border border-border">
							{report.data.items.map((it, i) => (
								<Item
									// biome-ignore lint/suspicious/noArrayIndexKey: 只读列表，同一条目可有多个同类命中
									key={`${it.seq}:${it.entryId}:${i}`}
									item={it}
									onLocate={onLocate}
								/>
							))}
						</ul>
					)}
					{report.data?.truncated && (
						<p className="text-faint">{t("share.protection.truncated")}</p>
					)}
				</>
			)}
			<p className="text-faint">
				{p.opens > 0 && p.lastOpenAt !== undefined
					? t("share.protection.opens", {
							n: p.opens,
							when: formatRelative(p.lastOpenAt),
						})
					: t("share.protection.noOpens")}
				{p.recordedFrom > share.createdAt && (
					<>
						{" · "}
						{t("share.protection.before", {
							when: new Date(p.recordedFrom).toLocaleString([], {
								dateStyle: "medium",
								timeStyle: "short",
							}),
						})}
					</>
				)}
			</p>
			{partial && (
				<div className="flex flex-wrap items-center gap-x-2 text-warn-ink">
					<span>
						{p.oldContent && t("share.protection.oldContent")}
						{p.oldContent && p.lostKeys > 0 && " "}
						{p.lostKeys > 0 &&
							t("share.protection.lostKeys", { n: p.lostKeys })}
					</span>
					{share.mode === "live" && onUseSnapshot && (
						<Button size="sm" variant="ghost" onClick={onUseSnapshot}>
							{t("share.protection.useSnapshot")}
						</Button>
					)}
				</div>
			)}
		</section>
	);
}
