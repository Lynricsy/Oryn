/**
 * 设置 → Bot → 某个 Bot：「模型」（`GET / PUT bots/{id}/model`），紧跟身份卡。
 * - 没选过时写明跟随通用设置，并给出通用设置现在的模型；选过之后给「跟随通用设置」。
 * - 选的模型用不了时在行下说明已改用通用设置、恢复后自动换回。
 */
import { type ReactNode, useState } from "react";
import { useTranslation } from "react-i18next";
import { useBotModel, usePutBotModel } from "../../api/bot-model-queries";
import type { Schemas } from "../../api/client";
import { pickedModel } from "../../components/model-picker/ModelField";
import {
	ModelPicker,
	modelKey,
} from "../../components/model-picker/ModelPicker";
import { ModelPickerPopover } from "../../components/model-picker/ModelPickerPopover";
import { GroupNote } from "../../components/settings/agent-config-ui";
import { Callout } from "../../components/ui/data";
import { ModelLogo } from "../../components/ui/ModelLogo";
import { Button, ErrorText, Spinner } from "../../components/ui/primitives";
import { LoadError, Skeleton } from "../../components/ui/QueryState";
import { Group, GroupList, GroupRow } from "../../components/ui/workbench";
import { modelBrand, shortModelName } from "../../lib/model-brand";

type ModelRef = Schemas["ModelRef"];

const fullName = (m: ModelRef) => `${m.provider}/${m.id}`;

export function BotModelCard({ botId }: { botId: string }): ReactNode {
	const { t } = useTranslation();
	const q = useBotModel(botId);
	const put = usePutBotModel(botId);
	const [picking, setPicking] = useState(false);
	const saved = q.data;
	// 保存中先显示所选的
	const model = put.isPending ? put.variables : saved?.model;
	const general = saved?.general;
	const shown = model ?? general;
	return (
		<Group
			title={t("botModel.title")}
			action={q.isFetching && !q.isPending && <Spinner />}
		>
			<LoadError query={q} />
			{q.isPending ? (
				<Skeleton count={1} />
			) : (
				saved && (
					<GroupList>
						<GroupRow
							icon="cpu"
							title={t("botModel.model")}
							meta={
								<span
									data-testid="bot-model-meta"
									className="inline-flex min-w-0 items-center gap-1.5"
								>
									{shown && (
										<ModelLogo
											model={shown.id}
											provider={shown.provider}
											size={12}
										/>
									)}
									<span className="truncate" title={shown && fullName(shown)}>
										{model
											? fullName(model)
											: general
												? t("botModel.followingNow", {
														model: shortModelName(
															general.id,
															modelBrand(general.id),
														),
													})
												: t("botModel.following")}
									</span>
								</span>
							}
							trailing={
								<>
									{model && (
										<Button
											size="sm"
											variant="ghost"
											pending={put.isPending}
											onClick={() => put.mutate(null)}
										>
											{t("botModel.follow")}
										</Button>
									)}
									<span className="relative inline-flex">
										<Button
											size="sm"
											aria-expanded={picking}
											pending={put.isPending}
											onClick={() => setPicking((v) => !v)}
										>
											{t("botModel.change")}
										</Button>
										{picking && (
											<ModelPickerPopover
												title={t("botModel.model")}
												onClose={() => setPicking(false)}
											>
												<ModelPicker
													free="model"
													selected={model ? modelKey(model) : undefined}
													onPick={(target) => {
														const picked = pickedModel(target);
														if (!picked) return;
														put.mutate(picked);
														setPicking(false);
													}}
												/>
											</ModelPickerPopover>
										)}
									</span>
								</>
							}
						/>
					</GroupList>
				)
			)}
			{saved?.unavailable && !put.isPending && (
				<Callout tone="warn" title={t("botModel.unavailable")}>
					{t("botModel.unavailableHint")}
				</Callout>
			)}
			<ErrorText error={put.error} />
			<GroupNote>{t("botModel.hint")}</GroupNote>
		</Group>
	);
}
