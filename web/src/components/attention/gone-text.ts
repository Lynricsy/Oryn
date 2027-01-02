/** 在别处没了的那件写什么：知道原因写原因，不知道只说不用答了。 */
import type { TFunction } from "i18next";
import { useTranslation } from "react-i18next";
import { requestOf, type WaitingEntry } from "../../lib/inbox";
import {
	type GoneWhy,
	notificationsStore,
	useNotifications,
} from "../../state/notifications";

const words = (t: TFunction, why: GoneWhy | undefined) =>
	t(`attention.quick.gone.${why ?? "plain"}`);

const whyOf = (
	all: Readonly<Record<string, GoneWhy>>,
	entry: WaitingEntry,
): GoneWhy | undefined => all[requestOf(entry) ?? ""];

/** 原因可能比「没了」晚到一步，到了就换上。 */
export function useGone(entry: WaitingEntry): {
	text: string;
	expired: boolean;
} {
	const { t } = useTranslation();
	const why = useNotifications((s) => whyOf(s.goneWhy, entry));
	return { text: words(t, why), expired: why === "expired" };
}

export const goneText = (entry: WaitingEntry, t: TFunction): string =>
	words(t, whyOf(notificationsStore.getState().goneWhy, entry));
