import { afterEach, expect, it } from "vitest";
import i18n from "../../i18n";
import type { WaitingEntry } from "../../lib/inbox";
import { notificationsStore } from "../../state/notifications";
import { goneText } from "./gone-text";

afterEach(() => notificationsStore.setState({ goneWhy: {} }));

it("Bot 的确认卡按它自己那条通知认原因，别的卡不受影响", () => {
	const card = (notificationId: string) =>
		({
			key: `bot:${notificationId}`,
			threadId: "t",
			since: 1,
			card: { notificationId },
		}) as WaitingEntry;
	notificationsStore
		.getState()
		.onResolved(["ntf_a"], Date.now(), "nothing_left");
	expect(goneText(card("ntf_a"), i18n.t)).toBe("别处已经清完了");
	expect(goneText(card("ntf_b"), i18n.t)).toBe("这件不用答了");
});
