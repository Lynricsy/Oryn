/** Bot 主线的菜单（模型、思考档位、查看过程、新对话、Bot 设置）：页头点名字、右侧栏点名字都是这一份。 */
import { useState } from "react";
import { useTranslation } from "react-i18next";
import { useNavigate } from "react-router";
import { createAssistantConversation } from "../../api/space-queries";
import { botSettingsPath } from "../../lib/bots";
import { intentGeneration } from "../../lib/intent";
import { useIndex } from "../../state/stores";
import { uiStore, useUi } from "../../state/ui";
import { useModelName, useThinkingOptions } from "../composer/ComposerMeta";
import { runTrayCommand } from "../thread/ModeBar";
import { AssistantAvatar } from "../ui/IdentityAvatar";
import { ModelLogo } from "../ui/ModelLogo";
import type { PanelSpec } from "../ui/menu-panel";
import type { MenuItem } from "../ui/primitives";
import { LevelGlyph } from "../ui/ThinkingDial";
import { useBotName } from "./bot-name";

export function useHeroMenu({
	threadId,
	botId,
	available,
}: {
	threadId: string;
	botId: string;
	available: boolean;
}): { items: MenuItem[]; sheet: () => PanelSpec; error: unknown } {
	const { t } = useTranslation();
	const navigate = useNavigate();
	const { model, short } = useModelName(threadId);
	const thinking = useThinkingOptions(threadId);
	const inProcess = useUi((s) => s.processFor === threadId);
	const [error, setError] = useState<unknown>(null);
	const items: MenuItem[] = [
		{
			key: "model",
			leading: (
				<ModelLogo provider={model?.provider} model={model?.id} size={14} />
			),
			label: t("model.title"),
			hint: short,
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
					} satisfies MenuItem,
				]
			: []),
		{
			key: "process",
			icon: "list",
			label: inProcess
				? t("mainline.process.back")
				: t("mainline.process.open"),
			onSelect: () =>
				uiStore.getState().setProcess(inProcess ? null : threadId),
		},
		{
			key: "new",
			icon: "plus",
			label: t("assistant.new"),
			disabled: !available,
			onSelect: () => {
				setError(null);
				const generation = intentGeneration();
				createAssistantConversation({ botId }).then((th) => {
					if (generation === intentGeneration())
						navigate(`/assistant/${th.id}`);
				}, setError);
			},
		},
		{
			key: "settings",
			icon: "settings",
			label: t("botHero.settings"),
			onSelect: () => navigate(botSettingsPath(botId)),
		},
	];
	const name = useBotName(botId);
	const state = useIndex((s) => s.threads[threadId]?.state);
	const sheet = (): PanelSpec => ({
		title: name,
		sub: state && <span>{t(`threadState.${state}`)}</span>,
		picture: <AssistantAvatar botId={botId} size={40} shape="circle" />,
		tiles: ["process", "new", "settings"],
		groups: [["model", "thinking"]],
	});
	return { items, sheet, error };
}
