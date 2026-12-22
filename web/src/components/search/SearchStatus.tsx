/** 内容搜索的一行状态：进行中（可取消），或命中数；有更多命中没返回时写明已截断至多少条。 */
import type { ReactNode } from "react";
import { useTranslation } from "react-i18next";
import { Button, Spinner } from "../ui/primitives";

export function SearchStatus({
	busy,
	onCancel,
	count,
	files,
	truncated,
}: {
	busy: boolean;
	onCancel?: () => void;
	count: number;
	files: number;
	truncated: boolean;
}): ReactNode {
	const { t } = useTranslation();
	return (
		<div className="flex h-7 shrink-0 items-center gap-2 text-muted text-xs">
			{busy ? (
				<>
					<Spinner size={12} />
					<span className="min-w-0 flex-1 truncate">
						{t("contentSearch.searching")}
					</span>
					{onCancel && (
						<Button size="sm" onClick={onCancel}>
							{t("contentSearch.cancel")}
						</Button>
					)}
				</>
			) : (
				count > 0 && (
					<span role="status" className={truncated ? "text-warn" : undefined}>
						{truncated
							? t("contentSearch.truncated", { n: count })
							: t("contentSearch.summary", { n: count, files })}
					</span>
				)
			)}
		</div>
	);
}
