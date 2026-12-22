/**
 * 提问卡的结果（`[Oryn question … · automatic] …`，见 `lib/oryn-message.ts`）在协调对话里的一行：结局，下面是原问题与主人的
 * 回答。问题与选项由协调者写，与提问卡一样只按纯文本显示。
 */
import type { ReactNode } from "react";
import { useTranslation } from "react-i18next";
import {
	describeOrynHeader,
	type OrynMessage,
	orynTone,
} from "../../lib/oryn-message";
import { Icon } from "../ui/icons";

export function QuestionLine({ msg }: { msg: OrynMessage }): ReactNode {
	const { t, i18n } = useTranslation();
	const tone = orynTone(msg);
	const q = msg.question;
	return (
		<div
			data-testid="question-line"
			className="flex min-w-0 flex-col gap-1 self-stretch py-0.5 text-muted text-xs"
		>
			<div className="flex min-w-0 items-center gap-1.5">
				<Icon
					name={
						tone === "ok"
							? "checkCircle"
							: tone === "warn"
								? "timer"
								: "xCircle"
					}
					size={13}
					weight="fill"
					aria-hidden
					className={`shrink-0 ${tone === "ok" ? "text-ok" : tone === "warn" ? "text-warn-ink" : "text-faint"}`}
				/>
				<span className="min-w-0 break-words">
					{describeOrynHeader(msg, t, i18n.language)}
				</span>
			</div>
			{q ? (
				<div className="ml-5 flex min-w-0 flex-col gap-1 whitespace-pre-wrap break-words border-border border-l-2 pl-2.5">
					<span>{q.question}</span>
					{q.selected.map((label) => (
						<span key={label} className="font-medium text-fg">
							{label}
						</span>
					))}
					{q.text && <span className="font-medium text-fg">{q.text}</span>}
				</div>
			) : (
				<div className="ml-5 whitespace-pre-wrap break-words">{msg.body}</div>
			)}
		</div>
	);
}
