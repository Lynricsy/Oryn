/**
 * Bot 详情里的「导出」（M47）：把这个 Bot 导出成 `oryn.bot` v1 包（`GET bots/{id}/export`），下载为 `<名字>.oryn-bot.json`。
 * 含身份、现行技能、归它的定时与备忘；专职 Bot 可勾选「含记忆」（私有记忆的工作日志），主 Bot 没有私有记忆，不给这个选项。
 */
import { type ReactNode, useState } from "react";
import { useTranslation } from "react-i18next";
import { useExportBot } from "../../api/bot-import-queries";
import {
	Button,
	Checkbox,
	ErrorText,
	Spinner,
} from "../../components/ui/primitives";
import { Group, GroupList, GroupRow } from "../../components/ui/workbench";
import { downloadBlob } from "../../lib/artifacts/download";
import { exportFileName } from "../../lib/bot-import";

export function BotExportCard({
	botId,
	name,
	isPrimary,
}: {
	botId: string;
	name: string;
	isPrimary: boolean;
}): ReactNode {
	const { t } = useTranslation();
	const run = useExportBot(botId);
	const [memory, setMemory] = useState(false);
	const withMemory = memory && !isPrimary;
	return (
		<Group title={t("botImport.export.title")}>
			<GroupList>
				<GroupRow
					icon="download"
					title={t("botImport.export.row")}
					meta={<span>{t("botImport.export.hint")}</span>}
					trailing={
						<>
							{!isPrimary && (
								// biome-ignore lint/a11y/noLabelWithoutControl: 控件为 Checkbox 组件（内含原生 input）
								<label className="inline-flex cursor-pointer items-center gap-1.5 text-muted text-xs">
									<Checkbox
										checked={memory}
										onChange={(e) => setMemory(e.target.checked)}
									/>
									{t("botImport.export.memory")}
								</label>
							)}
							<Button
								size="sm"
								icon="download"
								disabled={run.isPending}
								onClick={() =>
									run.mutate(withMemory, {
										onSuccess: (pkg) =>
											downloadBlob(
												new Blob([`${JSON.stringify(pkg, null, 2)}\n`], {
													type: "application/json",
												}),
												exportFileName(name),
											),
									})
								}
							>
								{run.isPending && <Spinner size={12} />}
								{t("botImport.export.action")}
							</Button>
						</>
					}
				>
					{run.error ? <ErrorText error={run.error} /> : null}
				</GroupRow>
			</GroupList>
		</Group>
	);
}
