import type { TFunction } from "i18next";
import { useShallow } from "zustand/react/shallow";
import type { Orb } from "../../api/client";
import { confirmAction } from "../../lib/confirm";
import { useIndex } from "../../state/stores";

/** 这个线程换走时找不到、一直保留着的旧环境；新换走的在前。 */
export function useKeptOrbs(threadId: string): Orb[] {
	return useIndex(
		useShallow((s) =>
			Object.values(s.orbs)
				.filter(
					(o) =>
						o.kept?.threadIds.includes(threadId) &&
						o.state !== "deleting" &&
						o.state !== "deleted",
				)
				.sort((a, b) => (b.kept?.since ?? 0) - (a.kept?.since ?? 0)),
		),
	);
}

/** 删除旧环境的确认：此刻找不到时写明无法确认里面还有什么。 */
export function confirmDeleteKept(
	orb: Pick<Orb, "missing">,
	t: TFunction,
): Promise<boolean> {
	return confirmAction({
		title: t("keptOrb.deleteConfirm"),
		body: t(orb.missing ? "keptOrb.deleteBodyMissing" : "keptOrb.deleteBody"),
		action: t("common.delete"),
		danger: true,
	});
}
