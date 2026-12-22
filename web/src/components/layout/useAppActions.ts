import { useTranslation } from "react-i18next";
import { useNavigate } from "react-router";
import { SECTION_ACTIONS, useRegisterActions } from "../../lib/actions";
import { leaveThen } from "../../lib/leave-page";
import { themeStore } from "../../state/theme";
import { uiStore } from "../../state/ui";
import { paletteStore, togglePalette } from "../palette/palette-state";
import { useSwitchSection } from "./useSection";

/** 会换页的动作先走未保存确认（快捷键在弹窗开着时也会触发）；从命令面板里选同样如此。 */
export function useAppActions(): void {
	const { t } = useTranslation();
	const navigate = useNavigate();
	const switchTo = useSwitchSection();
	const go = (path: string) => {
		const fromPalette = paletteStore.getState().open;
		leaveThen(t, () => {
			if (fromPalette) uiStore.getState().setSidebar(false);
			navigate(path);
		});
	};
	const switchSection: typeof switchTo = (section) =>
		leaveThen(t, () => switchTo(section));
	const assistant = () => switchSection("assistant");
	useRegisterActions({
		palette: togglePalette,
		newThread: () => go("/"),
		inbox: () => go("/inbox"),
		stats: () => go("/stats"),
		artifacts: () => go("/artifacts"),
		boxes: () => go("/boxes"),
		"providers-overview": () => go("/providers"),
		settings: () => go("/settings"),
		theme: () => themeStore.getState().cycleMode(),
		sidebar: () => uiStore.getState().toggleSidebar(),
		assistant,
		[SECTION_ACTIONS.threads]: () => switchSection("threads"),
		[SECTION_ACTIONS.assistant]: assistant,
		[SECTION_ACTIONS.projects]: () => switchSection("projects"),
		[SECTION_ACTIONS.more]: () => switchSection("more"),
	});
}
