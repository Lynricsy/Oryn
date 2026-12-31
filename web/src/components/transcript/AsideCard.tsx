/**
 * 旁问卡：agent 工作时发的问题与旁边的回答，下面一直写明有没有转给主任务。内容与状态都存在控制面，刷新、换设备后照样在。
 * 没有转的可以改成引导：原话发给主任务，一条只能改一次。
 */
import { type ReactNode, useState } from "react";
import { useTranslation } from "react-i18next";
import type { Schemas } from "../../api/client";
import { steerAside } from "../../state/actions";
import { useThread } from "../../state/stores";
import { Markdown } from "../markdown/Markdown";
import { visibleAnswer } from "../thread/BtwTopic";
import { Icon, type IconName } from "../ui/icons";
import { Button, ErrorText, Spinner } from "../ui/primitives";
import { useTranscriptContext } from "./context";

type Handling = Schemas["ThreadAsideHandling"];

const STATE_ICON: Record<Handling, IconName> = {
	none: "minusCircle",
	sending: "forward",
	sent: "checkCircle",
	original: "checkCircle",
	returned: "minusCircle",
	steered: "checkCircle",
};

export function AsideCard({ id }: { id: string }): ReactNode {
	const { t } = useTranslation();
	const { threadId, readOnly } = useTranscriptContext();
	const aside = useThread(threadId, (s) => s.asides[id]);
	const [pending, setPending] = useState(false);
	const [error, setError] = useState<unknown>(null);
	if (!aside) return null;
	const running = aside.status === "running";
	const answer = running ? visibleAnswer(aside.answer) : aside.answer;
	const steer = async () => {
		setError(null);
		setPending(true);
		try {
			await steerAside(threadId, aside);
		} catch (e) {
			setError(e);
		} finally {
			setPending(false);
		}
	};
	return (
		<section
			aria-label={t("aside.title")}
			data-testid="aside-card"
			data-handling={aside.handling}
			className="flex flex-col gap-2 rounded-lg border border-border bg-raised px-3.5 py-3"
		>
			<p className="flex items-center gap-1.5 font-medium text-2xs text-faint">
				<Icon name="chatText" size={12} aria-hidden />
				{t("aside.title")}
			</p>
			<p className="whitespace-pre-wrap break-words font-medium text-sm">
				{aside.question}
			</p>
			{answer && <Markdown text={answer} streaming={running} />}
			<div
				role="status"
				className="flex min-h-7 flex-wrap items-center gap-x-2 gap-y-1 text-muted text-xs"
			>
				{running && aside.handling === "none" ? (
					<>
						<Spinner size={12} />
						{t("aside.running")}
					</>
				) : (
					<span className="flex min-w-0 items-start gap-1.5">
						<Icon
							name={STATE_ICON[aside.handling]}
							size={13}
							className="mt-0.5 shrink-0"
							aria-hidden
						/>
						<span className="min-w-0 break-words">
							{t(`aside.handling.${aside.handling}`)}
						</span>
					</span>
				)}
				{aside.status === "done" && aside.handling === "none" && !readOnly && (
					<Button
						size="sm"
						disabled={pending}
						title={t("aside.steerHint")}
						onClick={() => void steer()}
					>
						{t("aside.steer")}
					</Button>
				)}
			</div>
			<ErrorText error={error} />
		</section>
	);
}
