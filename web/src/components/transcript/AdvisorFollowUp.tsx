/**
 * 更正前的轻标记：agent 说完结论后被顾问提醒、又补了一段时，顾问的原话随过程收起，这段补充会突兀地接在结论后面。
 * 标记写明它从哪来，点一下就地看顾问说了什么，不用展开整轮过程。
 */
import { type ReactNode, useMemo, useState } from "react";
import { useTranslation } from "react-i18next";
import { parseAdvisorMessage } from "../../lib/custom-messages";
import { useExpand } from "../../lib/use-expand";
import type { JsonRecord } from "../../state/message-builder";
import { Icon } from "../ui/icons";
import { AdvisorCard } from "./CustomMessages";

export function AdvisorFollowUp({
	messages,
	anchorKey,
	onToggle,
}: {
	/** 这段补充与上一段答复之间的顾问消息。 */
	messages: readonly JsonRecord[];
	/** 阅读锚点的键：开合前告诉列表停在这一行，展开的原话从它下面长出。 */
	anchorKey: string;
	onToggle: (anchorKey: string) => void;
}): ReactNode {
	const { t } = useTranslation();
	const [open, setOpen] = useState(false);
	const body = useExpand<HTMLDivElement>(open);
	const notes = useMemo(
		() => messages.map(parseAdvisorMessage).filter((p) => p !== null),
		[messages],
	);
	if (notes.length === 0) return null;
	return (
		<div
			data-testid="advisor-follow-up"
			data-fold-key={anchorKey}
			className="mb-1"
		>
			<button
				type="button"
				aria-expanded={open}
				onClick={() => {
					onToggle(anchorKey);
					setOpen(!open);
				}}
				className="tap flex h-6 items-center gap-1.5 rounded-md text-2xs text-faint transition-colors duration-150 hover:text-fg focus-visible:outline-2 focus-visible:outline-ring focus-visible:outline-offset-2"
			>
				<Icon name="lightbulb" size={12} aria-hidden />
				{t("transcript.advisor.followUp")}
				<Icon
					name="chevronRight"
					size={10}
					aria-hidden
					className={`text-ghost transition-transform duration-150 motion-reduce:transition-none ${open ? "rotate-90" : ""}`}
				/>
			</button>
			{body.shown && (
				<div ref={body.ref} className="flex flex-col gap-1.5 pt-1 pb-2">
					{notes.map((parsed, i) => (
						// biome-ignore lint/suspicious/noArrayIndexKey: 顾问消息落盘后不增删、不换序
						<AdvisorCard key={i} parsed={parsed} />
					))}
				</div>
			)}
		</div>
	);
}
