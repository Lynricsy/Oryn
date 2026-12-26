/**
 * 输入框上方的草稿冲突提示（跨设备同步，`state/composer-sync.ts`）：别的设备（或这台设备没能同步出去）的一份不同的草稿，
 * 由主人选择插到光标处、替换当前或丢弃；从不自动合并。占位在预览里显示为标签（`#1` 等），插入时占位表一并合并、撞号重编。
 */
import type { TFunction } from "i18next";
import type { ReactNode, RefObject } from "react";
import { useTranslation } from "react-i18next";
import { Link } from "react-router";
import { composerDeviceId } from "../../lib/composer-device";
import { decodeSyncState } from "../../lib/composer-sync-state";
import { findTokens, tokenLabel } from "../../lib/composer-tokens";
import { copyWithToast } from "../../lib/context-menu/selection-groups";
import {
	type ComposerConflict,
	dismissComposerConflict,
	insertComposerConflict,
	replaceWithComposerConflict,
	useComposerConflicts,
	withheldCount,
} from "../../state/composer-sync";
import { MODEL_SETTINGS } from "../SetupNeeds";
import { Icon } from "../ui/icons";

/** 预览文本：占位换成它的标签，附件只在别处显示。 */
function preview(c: ComposerConflict): string {
	const { tokens } = decodeSyncState(c.state);
	let out = "";
	let last = 0;
	for (const s of findTokens(c.text, tokens)) {
		out += `${c.text.slice(last, s.start)}[${tokenLabel(s.token.display)}]`;
		last = s.end;
	}
	return (out + c.text.slice(last)).trim();
}

/** 服务端还回来的消息（`withheld_return.go`、`outbox.go`）的标题与说明；别的冲突副本为 undefined。 */
function returnedNote(
	device: string,
	t: TFunction,
):
	| { title: string; hint: string; automatic?: boolean; noModel?: boolean }
	| undefined {
	const [, kind, why = ""] =
		/^(recalled|unsent)-tcc_[0-9A-Z]+-(.+)$/.exec(device) ?? [];
	const automatic =
		(kind === "unsent" || why === "main-auto") && why.endsWith("-auto");
	if (kind === "recalled")
		return {
			automatic,
			title: t("composer.sync.returnedTitle"),
			hint: automatic
				? t("composer.sync.unsentAuto", {
						why: t("composer.sync.returnedHint"),
					})
				: why === "main"
					? t("composer.sync.returnedHint")
					: t("composer.sync.returnedHintSubagent", { id: why }),
		};
	if (kind !== "unsent") return undefined;
	const [reason = ""] = why.split("-");
	const known = reason in UNSENT ? (reason as keyof typeof UNSENT) : "failed";
	return {
		automatic,
		noModel: known === "nomodel",
		title: t(
			known === "unknown" || known === "unsure"
				? "composer.sync.unsentTitleUnknown"
				: known === "nomodel"
					? "composer.sync.notStartedTitle"
					: "composer.sync.unsentTitle",
		),
		hint: automatic
			? t("composer.sync.unsentAuto", { why: t(UNSENT[known]) })
			: t(UNSENT[known]),
	};
}

const UNSENT = {
	unknown: "composer.sync.unsentUnknown",
	failed: "composer.sync.unsentFailed",
	archived: "composer.sync.unsentArchived",
	forbidden: "composer.sync.unsentForbidden",
	stopped: "composer.sync.unsentStopped",
	expired: "composer.sync.unsentExpired",
	noorb: "composer.sync.unsentNoOrb",
	unsure: "composer.sync.unsentUnsure",
	aborting: "composer.sync.unsentAborting",
	nomodel: "composer.sync.unsentNoModel",
} as const;

const ACTION =
	"inline-flex h-6 shrink-0 items-center rounded-md px-2 text-muted text-xs transition-colors hover:bg-hover hover:text-fg";

export function ComposerConflicts({
	threadId,
	inputRef,
}: {
	threadId: string;
	inputRef: RefObject<HTMLTextAreaElement | null>;
}): ReactNode {
	const { t } = useTranslation();
	const conflicts = useComposerConflicts(threadId);
	if (conflicts.length === 0) return null;
	const me = composerDeviceId();
	const focusAt = (at: number) =>
		requestAnimationFrame(() => {
			const el = inputRef.current;
			if (!el) return;
			el.focus({ preventScroll: true });
			el.setSelectionRange(at, at);
		});
	return (
		<div
			className="max-h-[40dvh] space-y-2 overflow-y-auto overscroll-contain px-3 pt-3"
			data-testid="composer-conflicts"
		>
			{conflicts.map((c) => {
				const returned = returnedNote(c.device, t);
				const title =
					returned?.title ??
					(c.device === me
						? t("composer.sync.conflictTitleSelf")
						: t("composer.sync.conflictTitle"));
				const files = decodeSyncState(c.state).attachments;
				const text = preview(c);
				const held = withheldCount(threadId, c.state);
				return (
					<section
						key={c.id}
						aria-label={title}
						className="rounded-lg border border-border bg-panel py-1.5 pr-1.5 pl-3 shadow-xs"
					>
						<p className="flex items-center gap-1.5 font-medium text-xs leading-5">
							<Icon
								name="info"
								size={13}
								aria-hidden
								className="shrink-0 text-muted"
							/>
							{title}
						</p>
						<p className="text-2xs text-faint leading-4">
							{returned?.hint ?? t("composer.sync.conflictHint")}
						</p>
						<p className="line-clamp-3 whitespace-pre-wrap break-words text-xs leading-5">
							{text || (files.length === 0 ? t("composer.sync.empty") : "")}
							{files.length > 0 && (
								<span className="inline-flex items-center gap-1 text-muted">
									{text ? " " : ""}
									<Icon name="attach" size={12} aria-hidden />
									{files.map((f) => f.name).join("、")}
								</span>
							)}
						</p>
						{held > 0 && (
							<p className="text-2xs text-warn-ink leading-4">
								{t("composer.sync.conflictWithheld", { count: held })}
							</p>
						)}
						<div className="flex justify-end gap-0.5">
							{returned?.noModel && (
								<Link to={MODEL_SETTINGS} className={ACTION}>
									{t("setup.modelAction")}
								</Link>
							)}
							{returned !== undefined && c.text !== "" && (
								<button
									type="button"
									className={ACTION}
									onClick={() => void copyWithToast(c.text)}
								>
									{t("common.copy")}
								</button>
							)}
							{/* 自动发来的不放进输入框：放进去就会作为主人的话发出 */}
							{!returned?.automatic && (
								<>
									<button
										type="button"
										className={ACTION}
										onClick={() => {
											const el = inputRef.current;
											const caret = el ? el.selectionStart : 0;
											focusAt(insertComposerConflict(threadId, c, caret));
										}}
									>
										{t("composer.sync.insert")}
									</button>
									<button
										type="button"
										className={ACTION}
										onClick={() => {
											replaceWithComposerConflict(threadId, c);
											focusAt(c.text.length);
										}}
									>
										{t("composer.sync.replace")}
									</button>
								</>
							)}
							<button
								type="button"
								className={ACTION}
								onClick={() => dismissComposerConflict(threadId, c)}
							>
								{t("composer.sync.dismiss")}
							</button>
						</div>
					</section>
				);
			})}
		</div>
	);
}
