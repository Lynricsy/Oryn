/**
 * 停靠在输入坞托盘里的 extension UI 对话框（select / confirm / input / editor / ask / askDialog / form），
 * 以及控制面挂出的守门人卡（select + `oryn.action = "gate_review"`，见 GateReviewCard）。
 * 多端镜像：每个订阅者都显示同一请求；任一端作答后控制面广播 `ui.resolved`，其余端自动关闭（先答者生效）。
 * 提交后等服务端确认收下才收起卡片、删草稿（`state/ask-send.ts`），没送达时卡片里说明原因（`AskSendStatus`）。
 * `ask` 超时：回 `{cancelled, timedOut}`，由 omp 取 recommended。
 * 全局助手的 MCP 授权卡（M43，`oryn.action === "request_mcp_authorization"`）：「去授权」在本端开始授权并打开地址（不作答），
 * 授权结果是手动回调（`manual`）时同时弹出与设置页共用的「粘贴回调链接」对话框，关掉后卡片里留重新打开的入口；
 * 「我已完成」作答 true、「取消」作答 false；控制面在授权完成后自行收起卡片。
 * 卡片 body（`SelectBody`、`ConfirmBody`、`McpAuthorizationBody`）与标题工具（`requestHeading`、`TitleDetail`）导出给
 * 「Bot 等你的」紧凑卡（`components/attention/WaitingCard.tsx`）复用，行为与输入坞里一致。
 */
import type { ParseKeys, TFunction } from "i18next";
import {
	createContext,
	type ReactNode,
	type RefObject,
	use,
	useContext,
	useEffect,
	useRef,
	useState,
} from "react";
import { useTranslation } from "react-i18next";
import { useNavigate } from "react-router";
import {
	openAuthorizeUrl,
	useAuthorizeMcpOAuthServer,
} from "../../api/mcp-oauth-queries";
import i18n from "../../i18n";
import { levelOf } from "../../lib/approval-level";
import { deskAskPath } from "../../lib/bots";
import {
	cardTitle,
	confirmLevel,
	confirmVerb,
	cutShort,
	parseConfirmCard,
	requestArgs,
} from "../../lib/confirm-card";
import { coreLabelKey, OMFG_SAVE_TITLE } from "../../lib/core-labels";
import {
	DESKTOP_ASK_DONE,
	DESKTOP_ASK_SKIP,
	parseDesktopAsk,
} from "../../lib/desktop-ask";
import { useFocusUnlessTyping } from "../../lib/focus";
import { gateHeading, parseGateCard } from "../../lib/gate-card";
import { splitConfirmRule } from "../../lib/omfg-rule";
import { quickHost } from "../../lib/quick-host";
import { elapsedSince } from "../../lib/server-clock";
import { callIdOf } from "../../lib/tool-approval";
import type {
	ExtensionUiRequest,
	ExtensionUiRequestOf,
	ExtensionUiResponse,
} from "../../omp/types";
import {
	ManualCallbackDialog,
	McpAuthorizeError,
} from "../../pages/settings/McpOAuthSettings";
import { useAskDraft } from "../../state/ask-drafts";
import { sendAskAnswer, useAskSend } from "../../state/ask-send";
import { frameAt } from "../../state/message-builder";
import { indexStore } from "../../state/stores";
import { uiStore } from "../../state/ui";
import { Markdown } from "../markdown/Markdown";
import { noticeBodyFormat } from "../transcript/NoticeLine";
import { CardScroll } from "../ui/CardScroll";
import { Badge } from "../ui/data";
import { IdentityAvatar } from "../ui/IdentityAvatar";
import { Icon, type IconName } from "../ui/icons";
import { Button, TextArea, TextInput } from "../ui/primitives";
import { ApprovalFooter, LevelBadge, OutsideContext } from "./ApprovalFooter";
import { Incomplete, useParams } from "./ApprovalParams";
import { AskBody, AskStepper, OPTION, OPTION_IDLE } from "./AskBody";
import { AskFormBody } from "./AskFormView";
import { AskScope, artifactOpener } from "./AskRich";
import { AskSendStatus } from "./AskSendStatus";
import { approvalTitle } from "./approval-title";
import { type Asker, useAsker } from "./asker";
import { ConfirmCardView, useCardExpired } from "./ConfirmCardView";
import { DeskAskLine, useDeskAskBeside } from "./DeskAskLine";
import { GateReviewBody } from "./GateReviewCard";
import { usePendingResizeCount } from "./OrbResize";
import { RuleCard } from "./RuleCard";
import {
	approvalIcon,
	ToolApprovalBody,
	useToolApproval,
} from "./ToolApprovalCard";
import { useDockRoom } from "./useDockRoom";

/** `message`：回答里带了密钥引用，改作为这条消息发出（`lib/ask-secret.ts`） */
export type Answer = (
	response: ExtensionUiResponse,
	message?: string,
	/** 拒绝时附的说明，先于拒绝送到（`state/ask-send.ts`） */
	note?: string,
) => void;

/**
 * 离超时还有几秒；没有时限、不知道是什么时候问的，或已经过点为 null。过了点还挂着的（环境冻结过）由 Core 决定收不收回，
 * 不能一打开就替主人答掉。
 */
function secondsLeft(
	timeoutMs: number | undefined,
	askedAt: number | undefined,
): number | null {
	if (!timeoutMs || askedAt === undefined) return null;
	const left = timeoutMs - elapsedSince(askedAt, Date.now());
	return left > 0 ? Math.ceil(left / 1000) : null;
}

/**
 * 提问的倒计时：从请求发出的时刻 `askedAt`（服务端时钟）算起，切走再回来、换设备看都一样。不知道是什么时候问的
 * （Oryn 重启后重放）就不倒数也不代答，由 Core 按它自己的时限收回。
 */
function useCountdown(
	timeoutMs: number | undefined,
	askedAt: number | undefined,
	onExpire: () => void,
): number | null {
	const [left, setLeft] = useState(() => secondsLeft(timeoutMs, askedAt));
	const expire = useRef(onExpire);
	expire.current = onExpire;
	useEffect(() => {
		if (secondsLeft(timeoutMs, askedAt) === null) return;
		const timer = setInterval(() => {
			const s = secondsLeft(timeoutMs, askedAt) ?? 0;
			setLeft(s);
			if (s === 0) {
				clearInterval(timer);
				expire.current();
			}
		}, 500);
		return () => clearInterval(timer);
	}, [timeoutMs, askedAt]);
	return left;
}

export function SelectBody({
	req,
	lead,
	answer,
}: {
	req: ExtensionUiRequestOf<"select">;
	lead?: ReactNode;
	answer: Answer;
}) {
	const { t } = useTranslation();
	// /omfg 的保存位置：Core 的固定英文选项显示为中文，回传的 value 仍是原文
	const labelOf = (opt: string) => {
		const key = req.title === OMFG_SAVE_TITLE ? coreLabelKey(opt) : undefined;
		return key ? t(key) : opt;
	};
	return (
		<CardScroll inset>
			{lead}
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
		</CardScroll>
	);
}

/** agent 的 `desktop_ask_user`：原因、提示与「完成 / 跳过 / 打开桌面」（作答值仍是原文选项）。 */
function DesktopAskBody({
	threadId,
	req,
	reason,
	answer,
}: {
	threadId: string;
	req: ExtensionUiRequestOf<"select">;
	reason: string;
	answer: Answer;
}) {
	const { t } = useTranslation();
	const reply = (value: string) =>
		answer({ type: "extension_ui_response", id: req.id, value });
	const navigate = useNavigate();
	const outside = use(OutsideContext) !== null;
	// 桌面就在这条线程的右侧栏里；Bot 的在它的电脑里，旁边打开的线程要先到它自己那页，
	// 快速提问小窗没有右侧栏，由主窗口打开（见 QuickPage 的 QuickEscape）
	const open = () => {
		const thread = indexStore.getState().threads[threadId];
		if (quickHost || outside || thread?.kind === "assistant")
			navigate(deskAskPath(threadId, thread));
		else uiStore.getState().openPanel("desktop");
	};
	return (
		<div data-testid="desktop-ask-card" className="flex min-h-0 flex-col gap-2">
			<CardScroll inset className="flex flex-col gap-2">
				<p className="whitespace-pre-wrap break-words text-sm">{reason}</p>
				<p className="text-muted text-xs">{t("deskPanel.control.askHint")}</p>
			</CardScroll>
			<div className="flex shrink-0 flex-wrap gap-1.5">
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
				<Button size="sm" variant="ghost" icon="monitor" onClick={open}>
					{t("deskPanel.control.openDesktop")}
				</Button>
			</div>
		</div>
	);
}

export function ConfirmBody({
	req,
	lead,
	answer,
}: {
	req: ExtensionUiRequestOf<"confirm">;
	lead?: ReactNode;
	answer: Answer;
}) {
	const { t } = useTranslation();
	// 全局助手确认卡的结构化卡面；没有时按帧的 message 显示
	const card = parseConfirmCard(req);
	const expired = useCardExpired(card);
	// 接口操作的参数列成了键值：要不要先看全文，仍按原始参数的长短算
	const params = useParams(
		card ? (requestArgs(card) ?? card.params) : undefined,
	);
	const incomplete = card !== null && cutShort(card);
	// 对话里也没有全文，只能拒绝；对话以外照样能批，写明内容不完整（主人定的）
	const blocked = use(OutsideContext) === null && incomplete;
	// /omfg 的 confirm 在 message 尾部拼着候选规则全文：拆出来用规则卡展示
	const ruled = card ? null : splitConfirmRule(req.message);
	const level = card ? confirmLevel(card) : "mid";
	const verb = card && confirmVerb(card);
	const reply = (confirmed: boolean) =>
		answer({ type: "extension_ui_response", id: req.id, confirmed });
	return (
		<div className="flex min-h-0 flex-col gap-3">
			<CardScroll inset>
				{lead}
				<div className="flex flex-col gap-3">
					{card ? (
						<ConfirmCardView
							card={card}
							message={req.message}
							expired={expired}
							params={params}
						/>
					) : (
						<p className="whitespace-pre-wrap text-sm">
							{ruled ? ruled.message : req.message}
						</p>
					)}
					{incomplete && <Incomplete denyOnly={blocked} />}
					{ruled && (
						<div className="max-h-48 overflow-y-auto rounded-md border border-border bg-panel/60 px-3 py-2.5">
							<RuleCard rule={ruled.rule} />
						</div>
					)}
				</div>
			</CardScroll>
			<ApprovalFooter
				armKey={params.unread ? `${req.id}:unread` : req.id}
				onReadAll={params.unread ? () => params.setOpen(true) : undefined}
				level={level}
				blocked={blocked}
				deny={card ? undefined : t("common.no")}
				approve={verb ? t(`ui.approval.verb.${verb}.ask`) : t("common.yes")}
				disabled={expired}
				onDeny={() => reply(false)}
				onApprove={() => reply(true)}
			/>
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
	lead,
	answer,
}: {
	req: ExtensionUiRequestOf<"confirm">;
	mcpKey: string;
	serverUrl: string;
	lead?: ReactNode;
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
		<div data-testid="mcp-auth-card" className="flex min-h-0 flex-col gap-2">
			<CardScroll inset>
				{lead}
				<div className="flex flex-col gap-2">
					{serverUrl && (
						<p className="break-all font-mono text-fg text-xs">{serverUrl}</p>
					)}
					<p className="text-muted text-xs">{t("mcpOAuth.card.hint")}</p>
					<McpAuthorizeError error={authorize.error} />
				</div>
			</CardScroll>
			<div className="flex shrink-0 flex-wrap gap-1.5">
				<Button
					size="sm"
					variant="primary"
					icon="external"
					busy={authorize.isPending}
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

interface TextBodyProps<M extends "input" | "editor"> {
	threadId: string;
	req: ExtensionUiRequestOf<M>;
	lead: ReactNode;
	answer: Answer;
}

/** input / editor 只有一段文字：它在草稿里的值与更新函数。`secret`：Core 标明要的是密码。 */
function useTextDraft(
	threadId: string,
	req: ExtensionUiRequestOf<"input"> | ExtensionUiRequestOf<"editor">,
	{ from = "", secret = false }: { from?: string; secret?: boolean },
): [string, (text: string) => void] {
	const { t } = useTranslation();
	const title = requestHeading(req, t).head;
	const draft = useAskDraft(threadId, { reqId: req.id, title });
	return [
		draft.answers[0]?.text ?? from,
		(text) =>
			draft.write(
				{ id: "", index: 0, label: "", from, secret },
				{ text, selected: [] },
			),
	];
}

function InputBody({ threadId, req, lead, answer }: TextBodyProps<"input">) {
	const { t } = useTranslation();
	const [value, onChange] = useTextDraft(threadId, req, {
		secret: req.secret,
	});
	const field = useFocusUnlessTyping<HTMLInputElement>();
	const submit = () => {
		if (!value && !req.allowEmpty) return;
		answer({ type: "extension_ui_response", id: req.id, value });
	};
	return (
		<>
			{lead && <CardScroll inset>{lead}</CardScroll>}
			<form
				className="flex shrink-0 gap-2"
				onSubmit={(e) => {
					e.preventDefault();
					submit();
				}}
			>
				<TextInput
					ref={field}
					aria-label={req.title}
					type={req.secret ? "password" : "text"}
					placeholder={req.placeholder}
					data-draft-kept=""
					value={value}
					onChange={(e) => onChange(e.target.value)}
				/>
				<Button
					type="submit"
					variant="accent"
					disabled={!value && !req.allowEmpty}
				>
					{t("common.submit")}
				</Button>
			</form>
		</>
	);
}

function EditorBody({ threadId, req, lead, answer }: TextBodyProps<"editor">) {
	const { t } = useTranslation();
	const [value, setValue] = useTextDraft(threadId, req, { from: req.prefill });
	const field = useFocusUnlessTyping<HTMLTextAreaElement>();
	return (
		<div className="flex min-h-0 flex-col gap-2">
			<CardScroll inset>
				{lead}
				<TextArea
					rows={8}
					aria-label={req.title}
					ref={field}
					data-draft-kept=""
					value={value}
					onChange={(e) => setValue(e.target.value)}
				/>
			</CardScroll>
			<div className="flex shrink-0 justify-end">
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

export function titleOf(
	req: ExtensionUiRequest,
	t: (k: ParseKeys) => string,
): string {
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
	t: TFunction,
): { head: string; detail: string } {
	const gate = parseGateCard(req);
	if (gate) return { head: gateHeading(gate, t), detail: "" };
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

/** 多行标题首行以外的部分，按命令输出同一套判定排成 Markdown 或等宽原文。 */
export function TitleDetail({ text }: { text: string }) {
	return (
		<div className="mb-2.5">
			{noticeBodyFormat(text) === "markdown" ? (
				<div className="text-fg [&_.md]:text-sm! [&_.md]:leading-relaxed!">
					<Markdown text={text} />
				</div>
			) : (
				<pre className="m-0 max-h-48 overflow-auto whitespace-pre-wrap rounded-md bg-inset px-2.5 py-2 font-mono text-2xs text-fg leading-relaxed [overflow-wrap:anywhere]">
					{text}
				</pre>
			)}
		</div>
	);
}

/** 卡片在 `RequestQueue` 里：限高与 `data-dock-card` 由外面那层管。 */
export const InQueueContext = createContext(false);
const NO_CARD: RefObject<HTMLElement | null> = { current: null };

/** 输入坞里待答卡片的外框：图标 + 标题 + 右侧操作的标题栏，下面是正文。Space 协调者的提问卡也用它。 */
export function RequestFrame({
	head,
	sub,
	icon = "message",
	mark,
	prominent = false,
	actions,
	wrap = false,
	bare = false,
	children,
	...rest
}: {
	head: string;
	/** 标题下的一行，如 agent 写的这一步要做什么 */
	sub?: string;
	icon?: IconName;
	/** 取代图标的头像：是谁在问 */
	mark?: ReactNode;
	/** 高风险的审批 */
	prominent?: boolean;
	/** 标题写全、放不下就折行：审批的标题里有要动的是哪一个 */
	wrap?: boolean;
	/** 不画标题栏：外面已经写了是谁在问 */
	bare?: boolean;
	actions: ReactNode;
	children: ReactNode;
	"data-testid"?: string;
}): ReactNode {
	const root = useRef<HTMLDivElement>(null);
	const nested = useContext(InQueueContext);
	useDockRoom(nested ? NO_CARD : root);
	return (
		<div
			{...rest}
			ref={root}
			data-dock-card={nested ? undefined : ""}
			role="dialog"
			aria-label={head}
			data-gate-prominent={prominent ? "" : undefined}
			className={`flex flex-col overflow-hidden ${nested ? "min-h-0 min-w-0 flex-1" : "max-h-dock-card"}`}
		>
			{!bare && (
				<div
					data-card-head=""
					className="flex shrink-0 items-center gap-2 border-[var(--glass-line)] border-b px-4 py-2.5"
				>
					{mark ?? (
						<span
							className={`grid h-5 w-5 shrink-0 place-items-center rounded-md ${prominent ? "bg-err/10 text-err" : "bg-accent-soft text-accent"}`}
						>
							<Icon name={icon} size={12} weight="fill" />
						</span>
					)}
					<div className="min-w-0 flex-1">
						<h3
							className={`m-0 font-medium text-fg text-sm ${wrap ? "[overflow-wrap:anywhere]" : "truncate"}`}
							title={head}
						>
							{head}
						</h3>
						{sub && (
							<p className="m-0 truncate text-muted text-xs" title={sub}>
								{sub}
							</p>
						)}
					</div>
					{actions}
				</div>
			)}
			{children}
		</div>
	);
}

export function UiRequestCard({
	threadId,
	req,
	queued,
	titled = false,
}: {
	threadId: string;
	req: ExtensionUiRequest;
	queued: number;
	/** 外面已经写了是哪条线程在问：表单没有自己的标题，那一行就不画 */
	titled?: boolean;
}): ReactNode {
	const { t } = useTranslation();
	const answer: Answer = (response, message, note) =>
		void (message === undefined && note === undefined
			? sendAskAnswer(threadId, response)
			: sendAskAnswer(threadId, response, {
					message,
					note: note === undefined ? undefined : { text: note },
				}));
	const send = useAskSend(threadId, req.id);
	const sending = send !== undefined && send.error === undefined;
	const beside = useDeskAskBeside(threadId, req.id);
	const timeout =
		"timeout" in req && typeof req.timeout === "number"
			? req.timeout
			: undefined;
	// orb 换配置的确认卡要等提问答完才展开，先计入排队数
	const waiting = queued + usePendingResizeCount(threadId);
	const left = useCountdown(timeout, frameAt({ ...req }), () =>
		answer({
			type: "extension_ui_response",
			id: req.id,
			cancelled: true,
			timedOut: true,
		}),
	);
	// 守门人卡（M42）：select 帧带 `oryn.action = "gate_review"`；不认识的 action 照常走 select 卡
	const gate = req.method === "select" ? parseGateCard(req) : null;
	const approval = useToolApproval(threadId, req);
	const confirm = parseConfirmCard(req);
	const level = levelOf(req, approval);
	const desk =
		req.method === "select" && !gate
			? parseDesktopAsk(req.title, req.options)
			: null;
	// 表单与守门人卡自己排正文与底栏
	const ownLayout = req.method === "form" || gate !== null;
	// 多问题的提问分步填写：自带进度、滚动区与底栏，标题栏照常给「忽略」
	const stepped =
		(req.method === "ask" || req.method === "askDialog") &&
		req.questions.length > 1;
	// 标题首行进标题栏、其余作正文（见 requestHeading）
	const { head, detail } = gate
		? splitHeading(t("ui.gate.head"))
		: approval
			? { head: approvalTitle(approval, t), detail: "" }
			: desk
				? splitHeading(
						t("deskPanel.control.askTitle", {
							kind: t(`deskPanel.control.kind.${desk.kind}`),
						}),
					)
				: requestHeading(req, t);
	const lead = detail && <TitleDetail text={detail} />;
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
			) : approval ? (
				<ToolApprovalBody
					id={req.id}
					approval={approval}
					said={send?.note?.text}
					answer={(value, note) =>
						answer(
							{ type: "extension_ui_response", id: req.id, value },
							undefined,
							note,
						)
					}
				/>
			) : desk ? (
				<DesktopAskBody
					threadId={threadId}
					req={req}
					reason={desk.reason}
					answer={answer}
				/>
			) : (
				<SelectBody req={req} lead={lead} answer={answer} />
			);
			break;
		case "confirm": {
			const mcp = mcpAuthorizationOf(req);
			body = mcp ? (
				<McpAuthorizationBody
					req={req}
					mcpKey={mcp.mcpKey}
					serverUrl={mcp.serverUrl}
					lead={lead}
					answer={answer}
				/>
			) : (
				<ConfirmBody req={req} lead={lead} answer={answer} />
			);
			break;
		}
		case "input":
			body = (
				<InputBody threadId={threadId} req={req} lead={lead} answer={answer} />
			);
			break;
		case "editor":
			body = (
				<EditorBody threadId={threadId} req={req} lead={lead} answer={answer} />
			);
			break;
		case "ask":
		case "askDialog":
			body = (
				<AskScope
					threadId={threadId}
					text={JSON.stringify(req.questions)}
					openArtifact={artifactOpener(threadId)}
				>
					{stepped ? (
						<AskStepper threadId={threadId} req={req} answer={answer} />
					) : (
						<AskBody threadId={threadId} req={req} answer={answer} />
					)}
				</AskScope>
			);
			break;
		case "form":
			body = (
				<AskFormBody
					threadId={threadId}
					req={req}
					answer={(r, message) => answer(r, message)}
				/>
			);
			break;
		default:
			return null;
	}
	// 没送达的留着整张，原因和「重试」在卡里
	if (desk && beside && send?.error === undefined)
		return <DeskAskLine reqId={req.id} reason={desk.reason} />;
	const frame = (title: string, asker?: Asker | null) => (
		<RequestFrame
			head={title}
			sub={approval?.intent}
			mark={
				asker && (
					<IdentityAvatar
						identity={asker.identity}
						of={asker.of}
						size={28}
						glyph={asker.glyph}
					/>
				)
			}
			prominent={level === "high"}
			wrap={level !== null}
			bare={titled && req.method === "form" && waiting === 0 && left === null}
			icon={
				level === "high"
					? "octagonAlert"
					: approval
						? approvalIcon(approval)
						: gate || confirm
							? "shield"
							: desk
								? "monitor"
								: "message"
			}
			actions={
				<>
					{level && (
						<LevelBadge level={level} command={approval?.kind === "command"} />
					)}
					{waiting > 0 && (
						<span className="text-faint text-xs tabular-nums">
							{t("ui.moreQueued", { count: waiting })}
						</span>
					)}
					{left !== null && (
						<Badge icon="timer" tone={left <= 10 ? "warn" : "neutral"}>
							{t("ui.timeLeft", { s: left })}
						</Badge>
					)}
					{/* 审批的「拒绝」就是取消的效果，不再另给「忽略」 */}
					{!ownLayout && !level && (
						<Button
							size="sm"
							variant="ghost"
							pending={sending}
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
				</>
			}
		>
			<AskSendStatus
				threadId={threadId}
				reqId={req.id}
				approval={level !== null}
			/>
			{/* 等服务端确认期间不能再改：改了的内容不会跟着这次提交走 */}
			<div
				inert={sending}
				// 平时只有正文滚；连底栏都放不下时（键盘弹出、窗口极矮）整块滚，按钮仍够得到
				className={`flex min-h-0 flex-1 flex-col overflow-y-auto overflow-x-hidden ${sending ? "opacity-60" : ""} ${ownLayout || stepped ? "" : "px-4 py-3"}`}
			>
				{body}
			</div>
		</RequestFrame>
	);
	return approval ? (
		<AskerOf threadId={threadId} toolCallId={callIdOf(req)}>
			{(asker) => frame(approvalTitle(approval, t, asker?.name), asker)}
		</AskerOf>
	) : (
		frame(head)
	);
}

/** 审批写明是谁在问：读身份设置，只有工具审批用得到。 */
function AskerOf({
	threadId,
	toolCallId,
	children,
}: {
	threadId: string;
	toolCallId: string | undefined;
	children: (asker: Asker | null) => ReactNode;
}): ReactNode {
	return children(useAsker(threadId, toolCallId));
}
