import { useNavigate } from "react-router";
import { SECTION_ACTIONS, useRegisterActions } from "../../lib/actions";
import { themeStore } from "../../state/theme";
import { uiStore } from "../../state/ui";
import { paletteStore, togglePalette } from "../palette/palette-state";
import { useSwitchSection } from "./useSection";

export function useAppActions(): void {
	const navigate = useNavigate();
	const switchSection = useSwitchSection();
	const go = (path: string) => {
		if (paletteStore.getState().open) uiStore.getState().setSidebar(false);
		navigate(path);
	};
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
