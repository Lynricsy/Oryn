/**
 * 全局助手确认卡的结构化卡面（`oryn.card`，见 `lib/confirm-card.ts`）：一句中文说明（时刻按本机时区）、一句出卡原因、
 * 批准截止（过了截止时显示「已作废」）、键值、改配置文件的前后对比（密钥已打码），以及可折叠的「详情」（参数 /
 * 提示词全文；控制面没给时用帧的英文正文）。作答按钮仍是 confirm 的「否 / 是」，由调用方放在下面。
 */
import { type ReactNode, useState } from "react";
import { useTranslation } from "react-i18next";
import i18n from "../../i18n";
import {
	type ConfirmCard,
	cardTitle,
	describeCard,
	describeFact,
} from "../../lib/confirm-card";
import {
	formatBytes,
	formatDateTime,
	formatShortDateTime,
} from "../../lib/format";
import { ShowAllLines } from "../../tool-render/all-lines";
import { DiffBlock, useLiveNow } from "../../tool-render/parts";
import "../../tool-render/tool-render.css";
import { languageFromPath } from "../../tool-render/util";
import { InfoTip } from "../ui/InfoTip";
import { Icon } from "../ui/icons";
import { ApprovalParams, type Params } from "./ApprovalParams";

/** 控制面给改过的密钥写的标记（`internal/coord/confirm_card.go` 的 `redactedChanged`）。 */
const REDACTED_CHANGED = "*** (changed)";

/** 卡是否已过批准截止；有截止时每 30 秒重算一次（截止只需精确到分钟）。 */
export function useCardExpired(card: ConfirmCard | null): boolean {
	const deadline = card?.deadline;
	const now = useLiveNow(deadline !== undefined, 30_000);
	return deadline !== undefined && now >= deadline;
}

export function ConfirmCardView({
	card,
	message,
	expired,
	params,
}: {
	card: ConfirmCard;
	/** 帧的英文正文：卡面没有参数全文时作详情 */
	message: string;
	/** 已过批准截止（`useCardExpired`） */
	expired: boolean;
	/** 参数全文的开合（`useParams(card.params)`） */
	params: Params;
}): ReactNode {
	const { t } = useTranslation();
	const line = describeCard(card, t, formatDateTime, (k) => i18n.exists(k));
	// 卡头写全了要对什么做什么，才不再写一遍；时刻、重复规则、付款内容这些卡头没有的照写
	const extra = card.at !== undefined || card.repeat !== undefined;
	const title = cardTitle(card, t, (k) => i18n.exists(k));
	const titled =
		title !== null &&
		((card.object !== undefined && title.includes(card.object)) ||
			(line !== null && title.toLowerCase().includes(line.toLowerCase())));
	// 认得出的卡面不再显示帧的英文正文。接口操作的参数列成键值，太长的在「内容」；原始请求只在「详情」里，先收着
	const request = card.facts.find((f) => f.key === "request")?.value;
	const facts = card.facts.filter((f) => f.key !== "request");
	const [raw, setRaw] = useState(false);
	const diff = card.diff;
	return (
		<div data-testid="confirm-card" className="flex flex-col gap-2.5">
			{line && titled && !extra ? null : line ? (
				<p
					data-testid="confirm-card-line"
					className="m-0 font-medium text-fg text-sm leading-5"
				>
					{line}
				</p>
			) : (
				<p className="m-0 whitespace-pre-wrap text-sm">{message}</p>
			)}
			{card.reason && (
				<p
					data-testid="confirm-card-reason"
					className="m-0 flex items-start gap-1.5 text-muted text-xs"
				>
					<Icon
						name="info"
						size={13}
						aria-hidden
						className="mt-px shrink-0 text-faint"
					/>
					<span>
						{t(`assistant.card.reason.${card.reason}`, {
							defaultValue: card.reason,
						})}
					</span>
				</p>
			)}
			{card.deadline !== undefined && (
				<p
					data-testid="confirm-card-deadline"
					className={`m-0 flex items-start gap-1.5 text-xs ${expired ? "text-err" : "text-warn-ink"}`}
				>
					<Icon name="timer" size={13} aria-hidden className="mt-px shrink-0" />
					<span>
						{t(
							expired
								? "assistant.card.deadlinePassed"
								: "assistant.card.deadline",
							{ time: formatShortDateTime(card.deadline) },
						)}
					</span>
				</p>
			)}
			{facts.length > 0 && (
				<dl className="m-0 grid grid-cols-[max-content_minmax(0,1fr)] gap-x-3 gap-y-1 text-xs">
					{facts.map((f) => {
						const { label, value } = describeFact(f, t);
						return (
							<div key={f.key} className="contents">
								<dt className="text-faint">{label}</dt>
								<dd className="m-0 min-w-0 whitespace-pre-wrap text-fg [overflow-wrap:anywhere]">
									{value}
								</dd>
							</div>
						);
					})}
				</dl>
			)}
			{diff && (
				<div data-testid="confirm-card-diff" className="flex flex-col gap-1">
					<p className="m-0 flex flex-wrap items-center gap-x-2 text-faint text-xs">
						<span className="font-mono text-fg">{diff.path}</span>
						{diff.created && <span>{t("assistant.card.diff.created")}</span>}
						{diff.deleted && <span>{t("assistant.card.diff.deleted")}</span>}
						<InfoTip label={t("ui.tipOf", { name: diff.path })}>
							{t("assistant.card.diff.redacted")}
						</InfoTip>
					</p>
					{diff.omitted ? (
						<p className="m-0 text-muted text-xs">
							{t("assistant.card.diff.omitted", {
								before: formatBytes(diff.beforeBytes),
								after: formatBytes(diff.afterBytes),
							})}
						</p>
					) : diff.unified ? (
						// `.tv-card` 只为提供 `--tv-*` 配色变量与等宽字体，外框由 DiffBlock 自己画
						<div
							className="tv-card"
							style={{ border: 0, background: "transparent" }}
						>
							<ShowAllLines value>
								<DiffBlock
									diff={diff.unified.replaceAll(
										REDACTED_CHANGED,
										`*** ${t("assistant.card.diff.changed")}`,
									)}
									lang={languageFromPath(diff.path)}
									maxLines={40}
								/>
							</ShowAllLines>
						</div>
					) : (
						<p className="m-0 text-muted text-xs">
							{t("assistant.card.diff.unchanged")}
						</p>
					)}
				</div>
			)}
			{card.params && (
				<ApprovalParams
					testId="confirm-card-details"
					text={card.params}
					label={t(
						request ? "assistant.card.content" : "assistant.card.details",
					)}
					params={params}
				/>
			)}
			{request && (
				<ApprovalParams
					testId="confirm-card-request"
					text={request}
					label={t("assistant.card.details")}
					// 参数都已逐行列出、没有「内容」一节时，要先看的全文就是这里
					params={
						params.long && !card.params
							? params
							: { open: raw, setOpen: setRaw, long: false, unread: false }
					}
				/>
			)}
		</div>
	);
}
