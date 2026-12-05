/**
 * 一触作答（收件箱的「等你处理」行与「Bot 等你的」卡共用）：完整问题按原文纯文本显示（不解析反引号等标记：审批要看清
 * 真正会执行的命令）+ 选项按钮，走 `POST notifications/{id}/answer`。作答成功或得到 409 `input_resolved`（已在别处作答 / 取消）
 * 都把这条通知记为已解决并调 `onDone`，这一块随之消失；409 另用 toast 说明。
 */
import { type ReactNode, useState } from "react";
import { useTranslation } from "react-i18next";
import { ApiError, api, unwrap } from "../../api/client";
import type { AttentionQuickAnswer } from "../../lib/attention";
import { notificationsStore } from "../../state/notifications";
import { showToast } from "../../state/toasts";
import { Icon } from "../ui/icons";
import { Button, ErrorText, Spinner } from "../ui/primitives";

export function QuickAnswer({
	id,
	quick,
	className = "",
	onDone,
}: {
	/** 通知 id */
	id: string;
	quick: AttentionQuickAnswer;
	/** 外层的内边距与底色（收件箱行与卡片各自对齐） */
	className?: string;
	/** 作答成功或已在别处作答 */
	onDone?: () => void;
}): ReactNode {
	const { t } = useTranslation();
	const [busy, setBusy] = useState<number | null>(null);
	const [error, setError] = useState<unknown>(null);
	const pick = async (option: number) => {
		setBusy(option);
		setError(null);
		try {
			await unwrap(
				api.POST("/api/v1/notifications/{id}/answer", {
					params: { path: { id } },
					body: { option },
				}),
			);
			notificationsStore.getState().onResolved([id], Date.now());
			onDone?.();
		} catch (e) {
			setBusy(null);
			if (e instanceof ApiError && e.code === "input_resolved") {
				showToast({ text: t("inbox.answeredElsewhere") });
				notificationsStore.getState().onResolved([id], Date.now());
				onDone?.();
				return;
			}
			setError(e);
		}
	};
	return (
		<div data-inbox-quick="" className={`flex flex-col gap-2.5 ${className}`}>
			<p className="flex items-start gap-2 rounded-md bg-panel px-3 py-2 text-fg text-sm">
				<Icon
					name="question"
					size={13}
					aria-hidden
					className="mt-[3px] shrink-0 text-accent-ink"
				/>
				<span
					data-inbox-question=""
					className="min-w-0 whitespace-pre-wrap break-words"
				>
					{quick.question}
				</span>
			</p>
			{/* biome-ignore lint/a11y/useSemanticElements: 一组作答按钮，不是表单字段集 */}
			<div
				role="group"
				aria-label={t("inbox.answer")}
				className="flex flex-wrap items-center gap-1.5"
			>
				{quick.options.map((o) => (
					<Button
						key={o.i}
						variant={o.role === "yes" ? "accent" : "secondary"}
						disabled={busy !== null}
						onClick={() => void pick(o.i)}
					>
						{busy === o.i && <Spinner size={13} />}
						{o.role
							? t(o.role === "yes" ? "common.yes" : "common.no")
							: o.label}
					</Button>
				))}
			</div>
			<ErrorText error={error} />
		</div>
	);
}
