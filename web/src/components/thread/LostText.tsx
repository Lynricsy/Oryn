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
	onDone,
	sensitive = false,
	testId,
}: {
	threadId: string;
	message: string;
	text: string;
	/** 先显示的样子：密码一类的遮住，主人点了才显示 */
	masked?: string;
	/** 已放进输入框或不要了 */
	onDone: () => void;
	/** 内容可能是密码、密钥：输入框会明文同步到服务端，只给复制和丢弃 */
	sensitive?: boolean;
	testId: string;
}): ReactNode {
	const { t } = useTranslation();
	const [revealed, setRevealed] = useState(false);
	return (
		<div
			role="status"
			data-testid={testId}
			className="mb-2 flex flex-col gap-1.5 rounded-lg border border-border bg-panel/70 px-2.5 py-2 text-xs"
		>
			<p className="break-words text-muted">{message}</p>
			<p className="max-h-32 overflow-y-auto whitespace-pre-wrap break-words text-fg">
				{revealed ? text : masked}
			</p>
			<div className="flex flex-wrap items-center gap-1.5">
				{!sensitive && (
					<Button
						size="sm"
						onClick={() => {
							insertIntoComposer(threadId, text);
							onDone();
						}}
					>
						{t("queue.lostToComposer")}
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
				<CopyButton text={text} />
				<Button size="sm" variant="ghost" onClick={onDone}>
					{t("queue.lostDiscard")}
				</Button>
			</div>
		</div>
	);
}
