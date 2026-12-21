/**
 * 停靠在输入坞托盘里的 extension UI 对话框（select / confirm / input / editor / ask / askDialog / form），
 * 以及控制面挂出的守门人卡（select + `oryn.action = "gate_review"`，见 GateReviewCard）。
 * 多端镜像：每个订阅者都显示同一请求；任一端作答后控制面广播 `ui.resolved`，其余端自动关闭（先答者生效）。
 * `ask` 超时：回 `{cancelled, timedOut}`，由 omp 取 recommended。
 * 全局助手的 MCP 授权卡（M43，`oryn.action === "request_mcp_authorization"`）：「去授权」在本端开始授权并打开地址（不作答），
 * 授权结果是手动回调（`manual`）时同时弹出与设置页共用的「粘贴回调链接」对话框，关掉后卡片里留重新打开的入口；
 * 「我已完成」作答 true、「取消」作答 false；控制面在授权完成后自行收起卡片。
 * 卡片 body（`SelectBody`、`ConfirmBody`、`McpAuthorizationBody`）与标题工具（`requestHeading`、`TitleDetail`）导出给
 * 「Bot 等你的」紧凑卡（`components/attention/WaitingCard.tsx`）复用，行为与输入坞里一致。
 */
import type { ParseKeys } from "i18next";
import { type ReactNode, useEffect, useRef, useState } from "react";
import { useTranslation } from "react-i18next";
import {
	openAuthorizeUrl,
	useAuthorizeMcpOAuthServer,
} from "../../api/mcp-oauth-queries";
import i18n from "../../i18n";
import { cardTitle, parseConfirmCard } from "../../lib/confirm-card";
import { coreLabelKey, OMFG_SAVE_TITLE } from "../../lib/core-labels";
import {
	DESKTOP_ASK_DONE,
	DESKTOP_ASK_SKIP,
	parseDesktopAsk,
} from "../../lib/desktop-ask";
import { parseGateCard } from "../../lib/gate-card";
import { splitConfirmRule } from "../../lib/omfg-rule";
import type {
	AskQuestion,
	ExtensionUiRequest,
	ExtensionUiRequestOf,
	ExtensionUiResponse,
} from "../../omp/types";
import {
	ManualCallbackDialog,
	McpAuthorizeError,
} from "../../pages/settings/McpOAuthSettings";
import { answerUi } from "../../state/actions";
import { uiStore } from "../../state/ui";
import { Markdown } from "../markdown/Markdown";
import { escapeAngles, noticeBodyFormat } from "../transcript/NoticeLine";
import { Badge } from "../ui/data";
import { Icon } from "../ui/icons";
import { Button, Checkbox, Radio, TextArea, TextInput } from "../ui/primitives";
import { AskFormBody } from "./AskFormView";
import { ConfirmCardView, useCardExpired } from "./ConfirmCardView";
import { GateReviewBody } from "./GateReviewCard";
import { RuleCard } from "./RuleCard";

/** 选项行：细描边半透明底，选中时强调色描边 + 浅强调底。 */
const OPTION =
	"rounded-lg border px-3 py-2 text-left text-sm transition-colors duration-150";
const OPTION_IDLE = "border-border bg-panel/60 hover:bg-hover";
const OPTION_ON = "border-accent bg-accent-soft";

export type Answer = (response: ExtensionUiResponse) => void;

function useCountdown(
	timeoutMs: number | undefined,
	onExpire: () => void,
): number | null {
	const [left, setLeft] = useState<number | null>(
		timeoutMs ? Math.ceil(timeoutMs / 1000) : null,
	);
	const expire = useRef(onExpire);
	expire.current = onExpire;
	useEffect(() => {
		if (!timeoutMs) return;
		const deadline = Date.now() + timeoutMs;
		const timer = setInterval(() => {
			const s = Math.max(0, Math.ceil((deadline - Date.now()) / 1000));
			setLeft(s);
			if (s === 0) {
				clearInterval(timer);
				expire.current();
			}
		}, 500);
		return () => clearInterval(timer);
	}, [timeoutMs]);
	return left;
}

export function SelectBody({
	req,
	answer,
}: {
	req: ExtensionUiRequestOf<"select">;
	answer: Answer;
}) {
	const { t } = useTranslation();
	// /omfg 的保存位置：Core 的固定英文选项显示为中文，回传的 value 仍是原文
	const labelOf = (opt: string) => {
		const key = req.title === OMFG_SAVE_TITLE ? coreLabelKey(opt) : undefined;
		return key ? t(key) : opt;
	};
	return (
		<div className="flex flex-col gap-1.5">
			{req.options.map((opt, i) => (
				<button
					key={opt}
					type="button"
					className={`${OPTION} ${OPTION_IDLE}`}
					onClick={() =>
						answer({ type: "extension_ui_response", id: req.id, value: opt })
					}
				>
					<div>{labelOf(opt)}</div>
					{req.optionDetails?.[i]?.description && (
						<div className="mt-0.5 text-muted text-xs">
							{req.optionDetails[i]?.description}
						</div>
					)}
				</button>
			))}
		</div>
	);
}

/** agent 的 `desktop_ask_user`：原因、提示与「完成 / 跳过 / 打开桌面」（作答值仍是原文选项）。 */
function DesktopAskBody({
	req,
	reason,
	answer,
}: {
	req: ExtensionUiRequestOf<"select">;
	reason: string;
	answer: Answer;
}) {
	const { t } = useTranslation();
	const reply = (value: string) =>
		answer({ type: "extension_ui_response", id: req.id, value });
	return (
		<div data-testid="desktop-ask-card" className="flex flex-col gap-2">
			<p className="whitespace-pre-wrap break-words text-sm">{reason}</p>
			<p className="text-muted text-xs">{t("deskPanel.control.askHint")}</p>
			<div className="flex flex-wrap gap-1.5">
				<Button
					size="sm"
					variant="primary"
					icon="check"
					onClick={() => reply(DESKTOP_ASK_DONE)}
				>
					{t("deskPanel.control.done")}
				</Button>
				<Button size="sm" onClick={() => reply(DESKTOP_ASK_SKIP)}>
					{t("deskPanel.control.skip")}
				</Button>
				<Button
					size="sm"
					variant="ghost"
					icon="monitor"
					onClick={() => uiStore.getState().openPanel("desktop")}
				>
					{t("deskPanel.control.openDesktop")}
				</Button>
			</div>
		</div>
	);
}

export function ConfirmBody({
	req,
	answer,
}: {
	req: ExtensionUiRequestOf<"confirm">;
	answer: Answer;
}) {
	const { t } = useTranslation();
	// 全局助手确认卡的结构化卡面；没有时按帧的 message 显示
	const card = parseConfirmCard(req);
	const expired = useCardExpired(card);
	// /omfg 的 confirm 在 message 尾部拼着候选规则全文：拆出来用规则卡展示
	const ruled = card ? null : splitConfirmRule(req.message);
	return (
		<div className="flex flex-col gap-3">
			{card ? (
				<ConfirmCardView card={card} message={req.message} expired={expired} />
			) : (
				<p className="whitespace-pre-wrap text-sm">
					{ruled ? ruled.message : req.message}
				</p>
			)}
			{ruled && (
				<div className="max-h-48 overflow-y-auto rounded-md border border-border bg-panel/60 px-3 py-2.5">
					<RuleCard rule={ruled.rule} />
				</div>
			)}
			<div className="flex justify-end gap-2">
				<Button
					onClick={() =>
						answer({
							type: "extension_ui_response",
							id: req.id,
							confirmed: false,
						})
					}
				>
					{t("common.no")}
				</Button>
				<Button
					variant="accent"
					disabled={expired}
					onClick={() =>
						answer({
							type: "extension_ui_response",
							id: req.id,
							confirmed: true,
						})
					}
				>
					{t("common.yes")}
				</Button>
			</div>
		</div>
	);
}

/** 确认卡帧 `oryn` 里 MCP 授权卡的字段；不是授权卡（或字段不全）时为 null。 */
export function mcpAuthorizationOf(
	req: ExtensionUiRequest,
): { mcpKey: string; serverUrl: string } | null {
	if (req.method !== "confirm" || !("oryn" in req)) return null;
	const oryn = req.oryn;
	if (typeof oryn !== "object" || oryn === null) return null;
	if (!("action" in oryn) || oryn.action !== "request_mcp_authorization")
		return null;
	const mcpKey = "mcpKey" in oryn ? oryn.mcpKey : undefined;
	const serverUrl = "serverUrl" in oryn ? oryn.serverUrl : undefined;
	if (typeof mcpKey !== "string" || !mcpKey) return null;
	return { mcpKey, serverUrl: typeof serverUrl === "string" ? serverUrl : "" };
}

/** 全局助手的 MCP 授权卡（M43）：服务器地址与「去授权 / 我已完成 / 取消」。 */
export function McpAuthorizationBody({
	req,
	mcpKey,
	serverUrl,
	answer,
}: {
	req: ExtensionUiRequestOf<"confirm">;
	mcpKey: string;
	serverUrl: string;
	answer: Answer;
}) {
	const { t } = useTranslation();
	const authorize = useAuthorizeMcpOAuthServer();
	/** 进行中的手动授权的回调地址（粘贴成功前保留「粘贴回调链接」入口） */
	const [manual, setManual] = useState<string | null>(null);
	const [pasting, setPasting] = useState(false);
	const reply = (confirmed: boolean) =>
		answer({ type: "extension_ui_response", id: req.id, confirmed });
	const start = () =>
		authorize.mutate(mcpKey, {
			onSuccess: (res) => {
				setManual(res.manual ? res.redirectUri : null);
				setPasting(res.manual);
				openAuthorizeUrl(res.authorizeUrl);
			},
		});
	return (
		<div data-testid="mcp-auth-card" className="flex flex-col gap-2">
			{serverUrl && (
				<p className="break-all font-mono text-fg text-xs">{serverUrl}</p>
			)}
			<p className="text-muted text-xs">{t("mcpOAuth.card.hint")}</p>
			<McpAuthorizeError error={authorize.error} />
			<div className="flex flex-wrap gap-1.5">
				<Button
					size="sm"
					variant="primary"
					icon="external"
					disabled={authorize.isPending}
					onClick={start}
				>
					{t("mcpOAuth.card.go")}
				</Button>
				{manual && (
					<Button size="sm" icon="link" onClick={() => setPasting(true)}>
						{t("mcpOAuth.pasteCallback")}
					</Button>
				)}
				<Button size="sm" icon="check" onClick={() => reply(true)}>
					{t("mcpOAuth.card.done")}
				</Button>
				<Button size="sm" variant="ghost" onClick={() => reply(false)}>
					{t("common.cancel")}
				</Button>
			</div>
			{manual && pasting && (
				<ManualCallbackDialog
					mcpKey={mcpKey}
					redirectUri={manual}
					onClose={() => setPasting(false)}
					onDone={() => {
						// 控制面在授权完成后自行收起卡片
						setPasting(false);
						setManual(null);
					}}
					onRestart={() => {
						setPasting(false);
						start();
					}}
				/>
			)}
		</div>
	);
}

function InputBody({
	req,
	answer,
}: {
	req: ExtensionUiRequestOf<"input">;
	answer: Answer;
}) {
	const { t } = useTranslation();
	const [value, setValue] = useState("");
	const submit = () => {
		if (!value && !req.allowEmpty) return;
		answer({ type: "extension_ui_response", id: req.id, value });
	};
	return (
		<form
			className="flex gap-2"
			onSubmit={(e) => {
				e.preventDefault();
				submit();
			}}
		>
			<TextInput
				autoFocus
				type={req.secret ? "password" : "text"}
				placeholder={req.placeholder}
				value={value}
				onChange={(e) => setValue(e.target.value)}
			/>
			<Button
				type="submit"
				variant="accent"
				disabled={!value && !req.allowEmpty}
			>
				{t("common.submit")}
			</Button>
		</form>
	);
}

function EditorBody({
	req,
	answer,
}: {
	req: ExtensionUiRequestOf<"editor">;
	answer: Answer;
}) {
	const { t } = useTranslation();
	const [value, setValue] = useState(req.prefill ?? "");
	return (
		<div className="flex flex-col gap-2">
			<TextArea
				rows={8}
				autoFocus
				value={value}
				onChange={(e) => setValue(e.target.value)}
			/>
			<div className="flex justify-end">
				<Button
					variant="accent"
					onClick={() =>
						answer({ type: "extension_ui_response", id: req.id, value })
					}
				>
					{t("common.submit")}
				</Button>
			</div>
		</div>
	);
}

interface QuestionAnswer {
	selected: string[];
	custom: string;
}

function QuestionBlock({
	q,
	value,
	onChange,
}: {
	q: AskQuestion;
	value: QuestionAnswer;
	onChange: (v: QuestionAnswer) => void;
}) {
	const { t } = useTranslation();
	return (
		<fieldset className="m-0 flex flex-col gap-1.5 border-0 p-0">
			{q.header && (
				<div className="font-medium text-2xs text-faint">{q.header}</div>
			)}
			<legend className="mb-1.5 font-medium text-fg text-sm leading-snug">
				{q.question}
			</legend>
			{q.options.map((opt, i) => {
				const checked = value.selected.includes(opt.label);
				const Control = q.multi ? Checkbox : Radio;
				return (
					// biome-ignore lint/a11y/noLabelWithoutControl: 控件为 Checkbox / Radio 组件（内含原生 input）
					<label
						key={opt.label}
						className={`flex cursor-pointer items-start gap-2.5 ${OPTION} ${checked ? OPTION_ON : OPTION_IDLE}`}
					>
						<Control
							name={q.id}
							className="mt-0.5"
							checked={checked}
							onChange={() =>
								onChange({
									...value,
									selected: q.multi
										? checked
											? value.selected.filter((l) => l !== opt.label)
											: [...value.selected, opt.label]
										: [opt.label],
								})
							}
						/>
						<span className="min-w-0 flex-1">
							<span className="text-fg text-sm">{opt.label}</span>
							{q.recommended === i && (
								<span className="ml-2 inline-flex align-middle">
									<Badge tone="accent">{t("ui.recommended")}</Badge>
								</span>
							)}
							{opt.description && (
								<span className="mt-0.5 block text-muted text-xs leading-relaxed">
									{opt.description}
								</span>
							)}
							{opt.preview && (
								<pre className="mt-1.5 max-h-32 overflow-auto rounded-md bg-inset p-2 font-mono text-2xs">
									{opt.preview}
								</pre>
							)}
						</span>
					</label>
				);
			})}
			<TextInput
				placeholder={t("ui.otherAnswer")}
				value={value.custom}
				className="rounded-lg bg-panel/75"
				onChange={(e) => onChange({ ...value, custom: e.target.value })}
			/>
		</fieldset>
	);
}

function AskBody({
	req,
	answer,
}: {
	req: ExtensionUiRequestOf<"ask"> | ExtensionUiRequestOf<"askDialog">;
	answer: Answer;
}) {
	const { t } = useTranslation();
	const questions = req.questions as AskQuestion[];
	const [answers, setAnswers] = useState<Record<string, QuestionAnswer>>(() =>
		Object.fromEntries(
			questions.map((q) => [q.id, { selected: [], custom: "" }]),
		),
	);
	const complete = questions.every((q) => {
		const a = answers[q.id];
		return a && (a.selected.length > 0 || a.custom.trim() !== "");
	});
	const submit = () => {
		if (req.method === "ask") {
			answer({
				type: "extension_ui_response",
				id: req.id,
				answers: questions.map((q) => {
					const a = answers[q.id] ?? { selected: [], custom: "" };
					return a.custom.trim()
						? {
								id: q.id,
								selectedOptions: a.selected,
								customInput: a.custom.trim(),
							}
						: { id: q.id, selectedOptions: a.selected };
				}),
			});
			return;
		}
		answer({
			type: "extension_ui_response",
			id: req.id,
			askDialog: {
				kind: "submit",
				results: questions.map((q) => {
					const a = answers[q.id] ?? { selected: [], custom: "" };
					return {
						id: q.id,
						question: q.question,
						options: q.options.map((o) => o.label),
						multi: q.multi === true,
						selectedOptions: a.selected,
						...(a.custom.trim() ? { customInput: a.custom.trim() } : {}),
					};
				}),
			},
		});
	};
	return (
		<div className="flex flex-col gap-4">
			{questions.map((q) => (
				<QuestionBlock
					key={q.id}
					q={q}
					value={answers[q.id] ?? { selected: [], custom: "" }}
					onChange={(v) => setAnswers((prev) => ({ ...prev, [q.id]: v }))}
				/>
			))}
			<div className="flex justify-end">
				<Button variant="accent" disabled={!complete} onClick={submit}>
					{t("common.submit")}
				</Button>
			</div>
		</div>
	);
}

function titleOf(req: ExtensionUiRequest, t: (k: ParseKeys) => string): string {
	if ("title" in req && typeof req.title === "string") {
		const key = coreLabelKey(req.title);
		return key ? t(key) : req.title;
	}
	if (req.method === "form") return t("ui.formTitle");
	return t("ui.askTitle");
}

/**
 * 控制面发起的确认卡（M19：助手的删除与对外公开动作）的标题：帧带 `oryn: {action, targetLabel}` 时用语言包
 * `assistant.confirm.<action>`；没有对应文案时返回 null，回落到帧的英文 `title`。
 */
function orynConfirmTitle(req: ExtensionUiRequest): string | null {
	if (req.method !== "confirm" || !("oryn" in req)) return null;
	const card = parseConfirmCard(req);
	const byCard =
		card && cardTitle(card, i18n.t.bind(i18n), (k) => i18n.exists(k));
	if (byCard) return byCard;
	const oryn = req.oryn;
	if (typeof oryn !== "object" || oryn === null) return null;
	if (!("action" in oryn) || !("targetLabel" in oryn)) return null;
	const { action, targetLabel } = oryn;
	if (typeof action !== "string" || typeof targetLabel !== "string")
		return null;
	const key = `assistant.confirm.${action}`;
	if (i18n.exists(key))
		return i18n.t(key as "assistant.confirm.delete_schedule", { targetLabel });
	// 带卡面的新动作还没有专门的标题：用通用的一句，不回落到英文
	return "card" in oryn ? i18n.t("assistant.card.heading") : null;
}

/**
 * 普通请求（非守门人卡、非桌面请求）的标题：确认卡优先用 `orynConfirmTitle`，否则帧的 `title`（Core 固定文案本地化）。
 * 标题可能是多行：Core 在 RPC 下没有审批对话框，工具审批走 select，整段提示（`Allow tool: …` + 参数）都在 title 里。
 * 标题栏只放首行（`head`），其余作正文（`detail`，交给 `TitleDetail`），免得命令 / 路径被截掉、盲批。
 */
export function requestHeading(
	req: ExtensionUiRequest,
	t: (k: ParseKeys) => string,
): { head: string; detail: string } {
	return splitHeading(orynConfirmTitle(req) ?? titleOf(req, t));
}

function splitHeading(text: string): { head: string; detail: string } {
	const [head = "", ...more] = text.split("\n");
	const detail = more
		.join("\n")
		.replace(/^(?:[ \t]*\n)+/, "")
		.trimEnd();
	return { head, detail };
}

/** Core `approvalHeader`（tools/approval.ts）在工具名之后的固定行。 */
const APPROVAL_ROW_RE = /^(Origin|Reason): (.+)$/;

/**
 * 多行标题首行以外的部分。工具审批（首行 `Allow tool: <名>`）的 `Origin:` / `Reason:` 是固定行，拆成键值；
 * 之后是各工具自己拼的参数（命令、路径、JSON），等宽原样。其余对话框的多行标题按命令输出同一套判定。
 */
export function TitleDetail({ head, text }: { head: string; text: string }) {
	const { t } = useTranslation();
	const pre = (body: string) => (
		<pre className="m-0 max-h-48 overflow-auto whitespace-pre-wrap rounded-md bg-inset px-2.5 py-2 font-mono text-2xs text-fg leading-relaxed [overflow-wrap:anywhere]">
			{body}
		</pre>
	);
	if (head.startsWith("Allow tool: ")) {
		const lines = text.split("\n");
		const rows: { key: string; value: string }[] = [];
		while (rows.length < lines.length) {
			const m = APPROVAL_ROW_RE.exec(lines[rows.length] ?? "");
			if (!m) break;
			rows.push({ key: m[1] ?? "", value: m[2] ?? "" });
		}
		const rest = lines.slice(rows.length).join("\n").trim();
		return (
			<div className="mb-2.5 flex flex-col gap-2">
				{rows.length > 0 && (
					<dl className="grid grid-cols-[max-content_minmax(0,1fr)] gap-x-3 gap-y-1 text-xs">
						{rows.map((r) => (
							<div key={r.key} className="contents">
								<dt className="text-faint">
									{r.key === "Origin"
										? t("ui.approvalOrigin")
										: t("ui.approvalReason")}
								</dt>
								<dd className="m-0 min-w-0 whitespace-pre-wrap text-fg">
									{r.value}
								</dd>
							</div>
						))}
					</dl>
				)}
				{rest && pre(rest)}
			</div>
		);
	}
	return (
		<div className="mb-2.5">
			{noticeBodyFormat(text) === "markdown" ? (
				<div className="text-fg [&_.md]:text-sm! [&_.md]:leading-relaxed!">
					<Markdown text={escapeAngles(text)} />
				</div>
			) : (
				pre(text)
			)}
		</div>
	);
}

export function UiRequestCard({
	threadId,
	req,
	queued,
}: {
	threadId: string;
	req: ExtensionUiRequest;
	queued: number;
}): ReactNode {
	const { t } = useTranslation();
	const answer: Answer = (response) => answerUi(threadId, response);
	const timeout =
		"timeout" in req && typeof req.timeout === "number"
			? req.timeout
			: undefined;
	const left = useCountdown(timeout, () =>
		answer({
			type: "extension_ui_response",
			id: req.id,
			cancelled: true,
			timedOut: true,
		}),
	);
	// 守门人卡（M42）：select 帧带 `oryn.action = "gate_review"`；不认识的 action 照常走 select 卡
	const gate = req.method === "select" ? parseGateCard(req) : null;
	const desk =
		req.method === "select" && !gate
			? parseDesktopAsk(req.title, req.options)
			: null;
	// 表单与守门人卡自己排正文与底栏
	const ownLayout = req.method === "form" || gate !== null;
	let body: ReactNode = null;
	switch (req.method) {
		case "select":
			body = gate ? (
				<GateReviewBody
					req={req}
					card={gate}
					answer={(value) =>
						answer({ type: "extension_ui_response", id: req.id, value })
					}
				/>
			) : desk ? (
				<DesktopAskBody req={req} reason={desk.reason} answer={answer} />
			) : (
				<SelectBody req={req} answer={answer} />
			);
			break;
		case "confirm": {
			const mcp = mcpAuthorizationOf(req);
			body = mcp ? (
				<McpAuthorizationBody
					req={req}
					mcpKey={mcp.mcpKey}
					serverUrl={mcp.serverUrl}
					answer={answer}
				/>
			) : (
				<ConfirmBody req={req} answer={answer} />
			);
			break;
		}
		case "input":
			body = <InputBody req={req} answer={answer} />;
			break;
		case "editor":
			body = <EditorBody req={req} answer={answer} />;
			break;
		case "ask":
		case "askDialog":
			body = <AskBody req={req} answer={answer} />;
			break;
		case "form":
			body = <AskFormBody threadId={threadId} req={req} answer={answer} />;
			break;
		default:
			return null;
	}
	// 标题首行进标题栏、其余作正文（见 requestHeading）
	const { head, detail } = gate
		? splitHeading(t("ui.gate.head"))
		: desk
			? splitHeading(
					t("deskPanel.control.askTitle", {
						kind: t(`deskPanel.control.kind.${desk.kind}`),
					}),
				)
			: requestHeading(req, t);
	return (
		<div
			role="dialog"
			aria-label={head}
			data-gate-prominent={gate?.prominent ? "" : undefined}
			className="flex max-h-[58dvh] flex-col overflow-hidden"
		>
			<div className="flex shrink-0 items-center gap-2 border-[var(--glass-line)] border-b px-4 py-2.5">
				<span
					className={`grid h-5 w-5 shrink-0 place-items-center rounded-md ${gate?.prominent ? "bg-warn/15 text-warn-ink" : "bg-accent-soft text-accent"}`}
				>
					<Icon
						name={
							gate
								? gate.prominent
									? "octagonAlert"
									: "shield"
								: desk
									? "monitor"
									: "message"
						}
						size={12}
						weight="fill"
					/>
				</span>
				<h3
					className="min-w-0 flex-1 truncate font-medium text-fg text-sm"
					title={head}
				>
					{head}
				</h3>
				{queued > 0 && (
					<span className="text-faint text-xs tabular-nums">
						{t("ui.moreQueued", { count: queued })}
					</span>
				)}
				{left !== null && (
					<Badge icon="timer" tone={left <= 10 ? "warn" : "neutral"}>
						{t("ui.timeLeft", { s: left })}
					</Badge>
				)}
				{/* 守门人卡的「拒绝」就是取消的效果，不再另给「忽略」 */}
				{!ownLayout && (
					<Button
						size="sm"
						variant="ghost"
						onClick={() =>
							answer({
								type: "extension_ui_response",
								id: req.id,
								cancelled: true,
							})
						}
					>
						{t("common.dismiss")}
					</Button>
				)}
			</div>
			{ownLayout ? (
				body
			) : (
				<div className="min-h-0 flex-1 overflow-y-auto px-4 py-3">
					{detail && <TitleDetail head={head} text={detail} />}
					{body}
				</div>
			)}
		</div>
	);
}
