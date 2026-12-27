/** 一段出错原文：先说一句人话，原文收在「详细信息」里。对话里的报错与线程报告共用。 */
import type { ReactNode } from "react";
import { useTranslation } from "react-i18next";
import { plainError } from "../../lib/model-error";

export function PlainError({
	message,
	note,
}: {
	message: string;
	/** 接在那句话后面的补充，如连续失败的次数 */
	note?: ReactNode;
}): ReactNode {
	const { t } = useTranslation();
	const { text, detail } = plainError(t, message);
	return (
		<>
			<span className="break-words">{text}</span>
			{note}
			{detail && (
				<details className="mt-0.5 text-muted">
					<summary className="cursor-pointer select-none hover:text-fg pointer-coarse:py-1.5">
						{t("actionError.detail")}
					</summary>
					<code className="mt-0.5 block whitespace-pre-wrap break-all font-mono">
						{detail}
					</code>
				</details>
			)}
		</>
	);
}
