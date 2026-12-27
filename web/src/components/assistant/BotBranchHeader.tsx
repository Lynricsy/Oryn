/**
 * 手机上的 Bot 旁支对话页头（非主线的助手对话，compact）：骨架是 `CompactHeader`（同线程页）——
 * 左侧栏圆钮；中间两行标题胶囊（标题卡图标 + 标题 / 所属 Bot + 它此刻的状态）；右边是右侧栏开关（角上写等你的件数）与
 * Bot 的头像圆钮（右下角标示「返回」，点了回到它的主线）。其余操作都在点标题打开的标题菜单里：宫格（新对话、文件库、归档）、
 * 状态块（回到主线、模型、思考档位）与「不进助手记忆」。
 *
 * iOS 26+ 的 App 里三件与标题菜单由原生 Liquid Glass 接管（lib/native-header.ts）：侧栏钮与标题胶囊由骨架登记；
 * 右边两枚钮登记成一枚工具胶囊，头像交给原生画（`NativeTool.avatar`，壳 bridge ≥ 21）。旧壳或头像还没准备好时
 * 右边两枚仍是网页画的，侧栏钮与标题胶囊照样原生。
 */
import { type ReactNode, useContext, useRef } from "react";
import { useTranslation } from "react-i18next";
import { useNavigate } from "react-router";
import { useAttention } from "../../api/attention-queries";
import { useBotIdentity } from "../../api/identity-queries";
import { botPath } from "../../lib/bots";
import type { NativeTool } from "../../lib/host";
import { useNativeAvatar } from "../../lib/native-avatar";
import {
	glyphHex,
	useNativeAvatarAvailable,
	useNativeHeaderActive,
	useNativeHeaderAvailable,
	useNativeHeaderPart,
	useSlotFrame,
} from "../../lib/native-header";
import { glyphTile, useNerdMask } from "../../lib/nerd-mask";
import { parseTitleCard } from "../../lib/title";
import type { ScreenHeaderLayout } from "../../pages/ThreadPage";
import { useIndex } from "../../state/stores";
import { uiStore } from "../../state/ui";
import { useModelName, useThinkingOptions } from "../composer/ComposerMeta";
import { RailToggle } from "../rail/RailToggle";
import { CompactHeader, type Row } from "../thread/CompactHeader";
import { runTrayCommand } from "../thread/ModeBar";
import { StatusDot, TitleGlyph } from "../ui/data";
import { ROUND_GLASS, ROUND_GLASS_HIDDEN } from "../ui/glass";
import { AssistantAvatar } from "../ui/IdentityAvatar";
import { Icon } from "../ui/icons";
import { ModelLogo } from "../ui/ModelLogo";
import { describeError, type MenuItem } from "../ui/primitives";
import { LevelGlyph } from "../ui/ThinkingDial";
import { HeroSideContext } from "./BotHeroHeader";
import { useBotName } from "./bot-name";
import { useConversationActions } from "./conversation-actions";

/** 头像钮里头像的边长（44px 圆钮四周各留 4）。 */
const AVATAR = 36;

export function BotBranchHeader({
	layout,
	threadId,
	botId,
	available,
}: {
	layout: ScreenHeaderLayout;
	threadId: string;
	botId: string;
	available: boolean;
}): ReactNode {
	const { t } = useTranslation();
	const navigate = useNavigate();
	const thread = useIndex((s) => s.threads[threadId]);
	const name = useBotName(botId);
	const { avatar } = useBotIdentity(botId);
	const waiting = useAttention(botId).data?.waiting.length ?? 0;
	const actions = useConversationActions({ threadId, botId, available });
	const { model, short } = useModelName(threadId);
	const thinking = useThinkingOptions(threadId);
	const toolsRef = useRef<HTMLDivElement>(null);
	const native = useNativeHeaderActive();
	const nativeOn = useNativeHeaderAvailable();
	const nativeAvatar = useNativeAvatar(avatar, useNativeAvatarAvailable());
	// 头像钮只在壳能画头像、且头像已准备好时交给原生；否则网页自己画（侧栏钮与标题胶囊照样原生）
	const toolsOn = nativeAvatar !== null;
	const toolsFrame = useSlotFrame(toolsRef, toolsOn);

	const card = parseTitleCard(thread?.title ?? "");
	const titleMask = useNerdMask(card.icon, nativeOn);
	const title = card.text || t("assistant.untitled");
	const side = useContext(HeroSideContext);
	const state = thread?.state;
	const failed = state === "error";
	const status =
		state === "working"
			? thread?.activity || t("botHero.working")
			: state === "awaiting_input"
				? t("botHero.waiting")
				: state === "provisioning"
					? t("botHero.starting")
					: failed
						? t("botHero.error")
						: "";
	const back = t("botBranch.backToMain", { name });
	const waitingText = t("attention.entry", { count: waiting });
	const goMain = () => navigate(botPath(botId));

	const quick: MenuItem[] = [
		actions.newItem,
		{
			key: "library",
			icon: "folder",
			label: t("library.title"),
			onSelect: actions.openLibrary,
		},
		actions.archiveItem,
	];
	const statusRows: Row[] = [
		{
			key: "main",
			leading: <AssistantAvatar size={16} shape="circle" botId={botId} />,
			label: back,
			...(waiting > 0 && { sub: waitingText }),
			native: {
				icon: { symbol: "arrow.uturn.left" },
				...(waiting > 0 && { sub: { text: waitingText }, dot: "accent" }),
			},
			onSelect: goMain,
		},
		{
			key: "model",
			leading: (
				<ModelLogo provider={model?.provider} model={model?.id} size={14} />
			),
			label: t("model.title"),
			...(short && { sub: short }),
			native: {
				icon: { symbol: "cpu" },
				...(short && { sub: { text: short } }),
			},
			onSelect: () => uiStore.getState().open({ kind: "model" }),
		},
		...(thinking.reasons
			? [
					{
						key: "thinking",
						icon: "brain",
						label: t("botHero.thinking"),
						hint: thinking.effective
							? t(`model.levels.${thinking.effective}`, {
									defaultValue: thinking.effective,
								})
							: undefined,
						children: thinking.options.map((l) => ({
							key: l,
							label: t(`model.levels.${l}`, { defaultValue: l }),
							leading: <LevelGlyph level={l} size={14} />,
							checked: l === thinking.configured,
							onSelect: () =>
								void runTrayCommand(threadId, {
									type: "set_thinking_level",
									level: l as "auto",
								}),
						})),
					} satisfies Row,
				]
			: []),
	];
	const groups: MenuItem[][] = actions.memoryItem ? [[actions.memoryItem]] : [];

	const tools: NativeTool[] = nativeAvatar
		? [
				...(side
					? [
							{
								id: "side",
								symbol: "sidebar.right",
								label: t("rail.open"),
								...(waiting > 0 && { dot: "accent" as const }),
							},
						]
					: []),
				{
					id: "main",
					symbol: "bubble.left.and.bubble.right",
					label: back,
					avatar: nativeAvatar,
					badge: "arrow.uturn.left",
				},
			]
		: [];
	useNativeHeaderPart(
		"tools",
		toolsFrame && {
			frame: toolsFrame,
			items: tools,
			onTap: (id) => {
				if (id === "main") goMain();
				else if (id === "side") side?.toggle();
			},
		},
		toolsOn,
	);

	const toolsNative = native && toolsOn;

	return (
		<CompactHeader
			id={threadId}
			testId="bot-branch-header"
			titleTestId="branch-title"
			metaTestId="branch-meta"
			veil={layout.veil}
			safeTop={layout.safeTop}
			title={title}
			glyph={card.icon && <TitleGlyph icon={card.icon} />}
			meta={[
				<span
					key="bot"
					className={`inline-flex shrink-0 items-center gap-1 ${failed ? "text-err" : ""}`}
				>
					<Icon name="branch" size={11} className="shrink-0 opacity-80" />
					{name}
				</span>,
				...(status
					? [
							<span
								key="status"
								className={`inline-flex min-w-0 items-center gap-1.5 ${failed ? "text-err" : ""}`}
							>
								{failed ? (
									<StatusDot tone="err" />
								) : (
									<span aria-hidden className="hero-status-dot" />
								)}
								<span aria-live="polite" className="min-w-0 truncate">
									{status}
								</span>
							</span>,
						]
					: []),
			]}
			error={actions.error ? describeError(actions.error, t) : undefined}
			quick={quick}
			status={statusRows}
			groups={groups}
			// 第二行是「⑂ Bot 名 · ● 状态」，标题卡图标同线程页
			native={({ dark, theme }) => ({
				icon: card.icon
					? glyphTile(card.icon, titleMask, glyphHex(dark))
					: undefined,
				meta: [
					{ text: name, icon: { symbol: "arrow.triangle.branch" } },
					...(status && theme
						? [
								{
									text: status,
									icon: {
										dot: failed ? theme.palette.err : theme.palette.brand,
									},
									...(failed && { tone: "err" as const }),
								},
							]
						: []),
				],
			})}
			trailing={
				<div
					ref={toolsRef}
					data-native-slot={toolsOn ? "tools" : undefined}
					className="flex shrink-0 items-center gap-1.5"
				>
					{side && (
						<RailToggle
							open={side.open}
							waiting={side.waiting}
							onToggle={() => side.toggle()}
							tabIndex={toolsNative ? -1 : undefined}
							className={toolsNative ? ROUND_GLASS_HIDDEN : ROUND_GLASS}
						/>
					)}
					<button
						type="button"
						data-testid="branch-main"
						aria-label={back}
						aria-hidden={toolsNative || undefined}
						tabIndex={toolsNative ? -1 : undefined}
						className={toolsNative ? ROUND_GLASS_HIDDEN : ROUND_GLASS}
						onClick={goMain}
					>
						<AssistantAvatar size={AVATAR} shape="circle" botId={botId} />
						<span
							aria-hidden
							className="absolute right-0 bottom-0 inline-grid h-[18px] w-[18px] place-items-center rounded-full bg-panel text-fg ring-1 ring-border"
						>
							<Icon name="reply" size={11} />
						</span>
					</button>
				</div>
			}
		>
			{actions.dialogs}
		</CompactHeader>
	);
}
