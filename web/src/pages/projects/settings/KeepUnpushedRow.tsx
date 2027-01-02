/** 项目设置里「保存没推送的代码」：开关（随表单保存）、现在存了多少，与确认后立刻执行的删除。 */
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import type { ReactNode } from "react";
import { useTranslation } from "react-i18next";
import { api, unwrap } from "../../../api/client";
import { SettingRow } from "../../../components/settings/SettingRow";
import { Icon } from "../../../components/ui/icons";
import { Button, ErrorText, Toggle } from "../../../components/ui/primitives";
import { LoadError } from "../../../components/ui/QueryState";
import { confirmAction } from "../../../lib/confirm";
import { formatBytes } from "../../../lib/format";
import { KeptCodeList } from "./KeptCodeList";

const key = (projectId: string) =>
	["projects", projectId, "kept-code"] as const;

export function KeepUnpushedRow({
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
	const some = !!kept && kept.repos > 0;
	return (
		<div data-testid="keep-unpushed" className="border-border border-t">
			<SettingRow
				title={t("keptCode.toggle")}
				tip={t("keptCode.toggleTip")}
				note={
					checked
						? undefined
						: t(some ? "keptCode.offKept" : "keptCode.offNone")
				}
			>
				<Toggle
					hideLabel
					checked={checked}
					onChange={onChange}
					label={t("keptCode.toggle")}
				/>
			</SettingRow>
			{some && (
				<div className="mb-3 flex min-h-11 items-center gap-2.5 rounded-md bg-inset py-1.5 pr-1.5 pl-3 text-sm">
					<Icon
						name="archive"
						size={15}
						aria-hidden
						className="shrink-0 text-muted"
					/>
					<span className="min-w-0 flex-1 tabular-nums">
						{t("keptCode.usage", {
							count: kept.repos,
							size: formatBytes(kept.bytes),
						})}
					</span>
					<Button
						size="sm"
						variant="danger"
						icon="trash"
						pending={remove.isPending}
						onClick={async () => {
							if (
								await confirmAction({
									title: t("keptCode.deleteAllConfirm"),
									art: {
										title: t("keptCode.deleteAllTitle"),
										picture: (
											<KeptCodeList projectId={projectId} count={kept.repos} />
										),
									},
									action: t("keptCode.deleteAll"),
									danger: true,
								})
							)
								remove.mutate();
						}}
					>
						{t("keptCode.deleteAllAsk")}
					</Button>
				</div>
			)}
			<LoadError query={usage} />
			<ErrorText error={remove.error} />
		</div>
	);
}
