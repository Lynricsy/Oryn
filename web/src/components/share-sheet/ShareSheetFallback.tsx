/**
 * 系统分享面板用不了时的自绘菜单（M52 S1）：复制、保存、邮件、二维码，按内容出现。
 * 全局只挂一个（`App.tsx`，与 `ConfirmHost` 同处），由 `openShareSheet` 打开。
 */
import { type ReactNode, useState } from "react";
import { useTranslation } from "react-i18next";
import { useStore } from "zustand";
import { downloadBlob } from "../../lib/artifacts/download";
import { copyToClipboard } from "../../lib/clipboard";
import {
	closeShareSheetFallback,
	type ShareSheetPayload,
	shareSheetStore,
} from "../../lib/share-sheet";
import { showToast } from "../../state/toasts";
import { Icon, type IconName } from "../ui/icons";
import { Button, Dialog } from "../ui/primitives";
import { QrCode } from "../ui/QrCode";

/** mailto: 链接的保守长度上限（同写作块）：超出时正文改走剪贴板。 */
const MAILTO_MAX = 1900;

/** 文字与链接合成的正文：文字在前，链接另起一行。 */
export function shareBody(p: ShareSheetPayload): string {
	return [p.text, p.url].filter(Boolean).join("\n\n");
}

function openLink(href: string): void {
	// 经真实链接点击打开：壳里的全局链接拦截把 mailto: 交给系统邮件应用
	const a = document.createElement("a");
	a.href = href;
	a.rel = "noopener";
	document.body.appendChild(a);
	a.click();
	a.remove();
}

function Item({
	icon,
	label,
	testId,
	onClick,
}: {
	icon: IconName;
	label: string;
	testId: string;
	onClick: () => void;
}): ReactNode {
	return (
		<li>
			<button
				type="button"
				data-testid={testId}
				onClick={onClick}
				className="flex w-full items-center gap-3 rounded-lg px-3 py-2 text-left text-sm transition-colors duration-150 hover:bg-hover"
			>
				<Icon name={icon} size={16} aria-hidden className="text-muted" />
				{label}
			</button>
		</li>
	);
}

function FallbackBody({ p }: { p: ShareSheetPayload }): ReactNode {
	const { t } = useTranslation();
	const [qr, setQr] = useState(false);
	const body = shareBody(p);
	const files = p.files ?? [];
	const copy = async () => {
		const ok = await copyToClipboard(p.url ?? body);
		showToast({ text: ok ? t("common.copied") : t("shareSheet.copyFailed") });
		if (ok) closeShareSheetFallback();
	};
	const save = () => {
		for (const f of files) downloadBlob(f.blob, f.name);
		closeShareSheetFallback();
	};
	const mail = async () => {
		const head = `mailto:?subject=${encodeURIComponent(p.title ?? "")}`;
		let href = `${head}&body=${encodeURIComponent(body)}`;
		if (href.length > MAILTO_MAX) {
			href = head;
			const ok = await copyToClipboard(body);
			if (ok) showToast({ text: t("shareSheet.mailBodyCopied") });
		}
		openLink(href);
		closeShareSheetFallback();
	};
	return (
		<div className="flex flex-col gap-3" data-testid="share-sheet-fallback">
			{(p.title || p.url || files.length > 0) && (
				<div className="min-w-0">
					{p.title && <p className="truncate font-medium text-sm">{p.title}</p>}
					{p.url && (
						<p className="truncate font-mono text-muted text-xs" title={p.url}>
							{p.url}
						</p>
					)}
					{files.length > 0 && (
						<p
							className="truncate text-muted text-xs"
							data-testid="share-sheet-files"
						>
							{files.map((f) => f.name).join("、")}
						</p>
					)}
				</div>
			)}
			<ul className="-mx-3 flex flex-col">
				{(p.url || body) && (
					<Item
						icon="copy"
						testId="share-sheet-copy"
						label={p.url ? t("shareSheet.copyLink") : t("shareSheet.copyText")}
						onClick={() => void copy()}
					/>
				)}
				{files.length > 0 && (
					<Item
						icon="download"
						testId="share-sheet-save"
						label={
							files.length === 1
								? t("shareSheet.save")
								: t("shareSheet.saveAll", { count: files.length })
						}
						onClick={save}
					/>
				)}
				{(p.url || body) && (
					<Item
						icon="envelope"
						testId="share-sheet-mail"
						label={t("shareSheet.mail")}
						onClick={() => void mail()}
					/>
				)}
				{p.url && (
					<Item
						icon="qr"
						testId="share-sheet-qr"
						label={qr ? t("shareSheet.hideQr") : t("shareSheet.qr")}
						onClick={() => setQr((v) => !v)}
					/>
				)}
			</ul>
			{qr && p.url && (
				<div className="flex flex-col items-center gap-2">
					<QrCode
						text={p.url}
						label={t("shareSheet.qrLabel")}
						testId="share-sheet-qr-code"
						className="h-44 w-44"
					/>
					<p className="text-center text-faint text-xs">
						{t("shareSheet.qrHint")}
					</p>
				</div>
			)}
		</div>
	);
}

export function ShareSheetFallback(): ReactNode {
	const { t } = useTranslation();
	const pending = useStore(shareSheetStore, (s) => s.pending);
	return (
		<Dialog
			open={pending !== null}
			onClose={closeShareSheetFallback}
			title={t("shareSheet.title")}
			footer={
				<Button onClick={closeShareSheetFallback}>{t("common.close")}</Button>
			}
		>
			{/* 换一份内容时重置二维码的展开状态 */}
			{pending && (
				<FallbackBody key={pending.url ?? pending.title} p={pending} />
			)}
		</Dialog>
	);
}
