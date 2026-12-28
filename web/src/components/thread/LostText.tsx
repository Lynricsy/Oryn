/** 写了一半的文字已经没有地方可存（排队消息已发出、提问已在别处作答等）：说明情况，让主人取回或丢弃。 */
import { type ReactNode, useState } from "react";
import { useTranslation } from "react-i18next";
import { insertIntoComposer } from "../../state/composer-drafts";
import { CopyButton } from "../ui/CopyButton";
import { Button } from "../ui/primitives";

export function LostText({
	threadId,
	message,
	text,
	masked = text,
	onSend,
	onDone,
	testId,
}: {
	/** 给了才能放进这个线程的输入框。提问的回答不给：输入框会写进本机并同步到服务端，而回答里可能有密码 */
	threadId?: string;
	message: string;
	/** 空的只说明情况，没有内容可取回 */
	text: string;
	/** 先显示的样子：密码一类的遮住，主人点了才显示 */
	masked?: string;
	/** 给了才能作为普通消息发给这个线程；失败由调用方提示 */
	onSend?: () => Promise<void>;
	/** 已放进输入框或不要了 */
	onDone: () => void;
	testId: string;
}): ReactNode {
	const { t } = useTranslation();
	const [revealed, setRevealed] = useState(false);
	const [sending, setSending] = useState(false);
	return (
		<div
			role="status"
			data-testid={testId}
			className="mb-2 flex flex-col gap-1.5 rounded-lg border border-border bg-panel/70 px-2.5 py-2 text-xs"
		>
			<p className="break-words text-muted">{message}</p>
			{text && (
				<p className="max-h-32 overflow-y-auto whitespace-pre-wrap break-words text-fg">
					{revealed ? text : masked}
				</p>
			)}
			<div className="flex flex-wrap items-center gap-1.5">
				{threadId !== undefined && (
					<Button
						size="sm"
						onClick={() => {
							insertIntoComposer(threadId, text, { own: true });
							onDone();
						}}
					>
						{t("queue.lostToComposer")}
					</Button>
				)}
				{onSend && (
					<Button
						size="sm"
						pending={sending}
						onClick={() => {
							setSending(true);
							void onSend().finally(() => setSending(false));
						}}
					>
						{t("ui.lostSend")}
					</Button>
				)}
				{masked !== text && (
					<Button
						size="sm"
						variant="ghost"
						onClick={() => setRevealed((v) => !v)}
					>
						{t(revealed ? "ui.lostHide" : "ui.lostShow")}
					</Button>
				)}
				{text && <CopyButton text={text} />}
				<Button size="sm" variant="ghost" onClick={onDone}>
					{t(text ? "queue.lostDiscard" : "ui.lostOk")}
				</Button>
			</div>
		</div>
	);
}
