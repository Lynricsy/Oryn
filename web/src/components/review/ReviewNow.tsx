/** 最新回复下的「换人查」：没查过、不查了、停了或收下了的，随时能查一遍。 */
import { type ReactNode, useState } from "react";
import { useTranslation } from "react-i18next";
import { actOnReview } from "../../api/review-queries";
import { reviewBody } from "../../lib/review-pick";
import { useThread } from "../../state/stores";
import { showToast } from "../../state/toasts";
import { useRoleOptions } from "../composer/RoleCapsule";
import { Icon } from "../ui/icons";
import { describeError } from "../ui/primitives";
import { useChecker } from "./pick";
import { useCheckable, useReviewChoice, useThreadDoer } from "./thread-pick";

export function ReviewNow(props: {
	threadId: string;
	className: string;
}): ReactNode {
	const checkable = useCheckable(props.threadId);
	const open = useThread(props.threadId, (s) => {
		const state = s.thread?.review?.state ?? "idle";
		return (
			s.thread?.state === "idle" &&
			(state === "idle" ||
				state === "skipped" ||
				state === "stopped" ||
				state === "accepted")
		);
	});
	return checkable && open ? <Action {...props} /> : null;
}

function Action({
	threadId,
	className,
}: {
	threadId: string;
	className: string;
}): ReactNode {
	const { t } = useTranslation();
	const [busy, setBusy] = useState(false);
	const accepted = useThread(
		threadId,
		(s) => s.thread?.review?.state === "accepted",
	);
	const choice = useReviewChoice(threadId);
	const checker = useChecker(choice, useThreadDoer(threadId), useRoleOptions());
	if (!checker) return null;
	const label = t(accepted ? "crosscheck.pick.again" : "crosscheck.pick.now");
	const go = async () => {
		setBusy(true);
		try {
			const { focus, ...who } = reviewBody(choice, checker);
			await actOnReview(threadId, {
				action: "check",
				...who,
				...(focus ? { text: focus } : {}),
			});
		} catch (e) {
			showToast({ tone: "err", text: describeError(e, t) });
		}
		setBusy(false);
	};
	return (
		<button
			type="button"
			className={className}
			disabled={busy}
			title={label}
			onClick={() => void go()}
		>
			<Icon name="checkSquare" size={13} />
			<span className="@max-md:sr-only">{label}</span>
		</button>
	);
}
