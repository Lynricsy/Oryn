/** 线程里的「做完换人查」：选择器与模型旁那一枚共用的设置。 */
import { type ReactNode, useMemo, useState } from "react";
import { useTranslation } from "react-i18next";
import { useModelCatalog } from "../../api/model-catalog-queries";
import { putReview } from "../../api/review-queries";
import { parseModelInput } from "../../lib/model-picker";
import {
	type Doer,
	type ReviewChoice,
	resolveChecker,
	reviewBody,
} from "../../lib/review-pick";
import { useBreakpoint } from "../../lib/viewport";
import { useThread } from "../../state/stores";
import { showToast } from "../../state/toasts";
import { uiStore } from "../../state/ui";
import { useRoleOptions } from "../composer/RoleCapsule";
import { catalogPickerModels } from "../model-picker/ModelPicker";
import { useOrbOf } from "../thread/ThreadHeader";
import { describeError } from "../ui/primitives";
import { CheckerPill, type ReviewPicking } from "./pick";
import { useDoer } from "./who";

/** 这条线程的活能不能换人查：要有一台自己的 orb（runner、box、电脑上的改动取不出来）。 */
export function useCheckable(threadId: string): boolean {
	const orb = useOrbOf(threadId);
	return (
		orb !== undefined &&
		orb.state !== "deleted" &&
		orb.kind !== "runner" &&
		!orb.box &&
		!orb.computer &&
		!orb.coordinator
	);
}

/** 谁在做，和它现在的模型。 */
export function useThreadDoer(threadId: string): Doer {
	const who = useDoer(threadId);
	const live = useThread(threadId, (s) => s.state?.model);
	const stored = useThread(threadId, (s) => s.thread?.model);
	const model = live ?? stored;
	return useMemo(
		() => ({
			who,
			model: model && { provider: model.provider, id: model.id },
		}),
		[who, model],
	);
}

export function useReviewChoice(threadId: string): ReviewChoice {
	const r = useThread(threadId, (s) => s.thread?.review);
	const { enabled, role, model, thinkingLevel, focus } = r ?? {};
	return useMemo(
		() => ({
			on: enabled ?? false,
			role,
			model: model ? parseModelInput(model) : undefined,
			thinking: thinkingLevel,
			focus,
		}),
		[enabled, role, model, thinkingLevel, focus],
	);
}

export function useThreadReviewPicking(
	threadId: string,
): ReviewPicking | undefined {
	const { i18n } = useTranslation();
	const checkable = useCheckable(threadId);
	const choice = useReviewChoice(threadId);
	const doer = useThreadDoer(threadId);
	const roles = useRoleOptions();
	const models = useModelCatalog().data;
	const [busy, setBusy] = useState(false);
	if (!checkable) return undefined;
	const onChange = async (next: ReviewChoice) => {
		const checker = resolveChecker(
			next,
			doer,
			roles,
			catalogPickerModels(models),
		);
		if (next.on && !checker) return;
		setBusy(true);
		try {
			await putReview(threadId, {
				enabled: next.on,
				...(next.on && checker ? reviewBody(next, checker) : {}),
			});
		} catch (e) {
			showToast({ tone: "err", text: describeError(e, i18n.t) });
		}
		setBusy(false);
	};
	return {
		choice,
		doer,
		roles,
		busy,
		onChange: (next) => void onChange(next),
	};
}

/** 输入坞模型旁边：谁来查。手机上放不下，只在选择器里。 */
export function ThreadCheckerPill({
	threadId,
}: {
	threadId: string;
}): ReactNode {
	const review = useThreadReviewPicking(threadId);
	const phone = useBreakpoint() === "compact";
	if (!review?.choice.on || phone) return null;
	return (
		<CheckerPill
			small
			review={review}
			onOpen={() => uiStore.getState().open({ kind: "model", checker: true })}
		/>
	);
}
