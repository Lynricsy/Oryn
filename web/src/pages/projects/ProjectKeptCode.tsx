/** 项目设置里「保存没推送的代码」：开关（随表单保存）、现在存了多少，与立即生效的删除。 */
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import type { ReactNode } from "react";
import { useTranslation } from "react-i18next";
import { api, unwrap } from "../../api/client";
import { Button, ErrorText, Toggle } from "../../components/ui/primitives";
import { confirmAction } from "../../lib/confirm";
import { formatBytes } from "../../lib/format";

const key = (projectId: string) =>
	["projects", projectId, "kept-code"] as const;

export function KeepUnpushedToggle({
	projectId,
	checked,
	onChange,
}: {
	projectId: string;
	checked: boolean;
	onChange: (v: boolean) => void;
}): ReactNode {
	const { t } = useTranslation();
	const qc = useQueryClient();
	const params = { params: { path: { id: projectId } } };
	const usage = useQuery({
		queryKey: key(projectId),
		queryFn: () => unwrap(api.GET("/api/v1/projects/{id}/kept-code", params)),
	});
	const remove = useMutation({
		mutationFn: () =>
			unwrap(api.DELETE("/api/v1/projects/{id}/kept-code", params)),
		onSuccess: () => qc.invalidateQueries({ queryKey: key(projectId) }),
	});
	const kept = usage.data;
	return (
		<div className="flex flex-col gap-1" data-testid="keep-unpushed">
			<Toggle
				checked={checked}
				onChange={onChange}
				label={t("keptCode.toggle")}
			/>
			<span className="text-faint text-xs">{t("keptCode.toggleHint")}</span>
			{kept && kept.repos > 0 && (
				<div className="flex flex-wrap items-center gap-2 text-muted text-xs">
					{t("keptCode.usage", {
						count: kept.repos,
						size: formatBytes(kept.bytes),
					})}
					<Button
						size="sm"
						variant="danger"
						disabled={remove.isPending}
						onClick={async () => {
							if (
								await confirmAction({
									title: t("keptCode.deleteAllConfirm"),
									body: t("keptCode.deleteAllBody"),
									action: t("common.delete"),
									danger: true,
								})
							)
								remove.mutate();
						}}
					>
						{t("keptCode.deleteAll")}
					</Button>
				</div>
			)}
			<ErrorText error={usage.error ?? remove.error} />
		</div>
	);
}
