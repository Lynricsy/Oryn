/**
 * 设置 → Bots → 某个 Bot：「顾问」（`GET / PUT bots/{id}/advisor`），紧跟每日回顾卡。
 * - 顾问是第二个模型，旁听这个 Bot 的每个回合，发现问题时插入建议（严重时会把它叫回来再改一次），多花一份模型调用。
 * - 开关写明全局默认（`config.yml` 的 `advisor.enabled`）；改过之后给「跟随全局」（`on: null`）。
 * - 顾问用的模型（`advisor` 角色，没配时 `slow` 角色）；都没配时提示 Core 会自动选择、可能产生额外费用。
 * - 改动在这个 Bot 的对话静止后重启时生效。
 */
import type { ReactNode } from "react";
import { useTranslation } from "react-i18next";
import { useBotAdvisor, usePutBotAdvisor } from "../../api/advisor-queries";
import { GroupNote } from "../../components/settings/agent-config-ui";
import {
	Button,
	ErrorText,
	Spinner,
	Toggle,
} from "../../components/ui/primitives";
import { Group, GroupList, GroupRow } from "../../components/ui/workbench";

export function BotAdvisorCard({ botId }: { botId: string }): ReactNode {
	const { t } = useTranslation();
	const q = useBotAdvisor(botId);
	const put = usePutBotAdvisor(botId);
	const a = q.data;
	// 保存中先显示所选的
	const on = put.isPending && put.variables !== null ? put.variables : a?.on;
	return (
		<Group
			title={t("botAdvisor.title")}
			action={(q.isFetching || put.isPending) && <Spinner />}
		>
			{q.data && <ErrorText error={q.error} />}
			{q.isPending ? (
				<Spinner />
			) : q.isLoadingError ? (
				<ErrorText error={q.error} />
			) : (
				a && (
					<GroupList>
						<GroupRow
							icon="lightbulb"
							title={t("botAdvisor.switch")}
							meta={
								<span data-testid="bot-advisor-meta">
									{t(a.global ? "botAdvisor.globalOn" : "botAdvisor.globalOff")}
									{a.custom && ` · ${t("botAdvisor.custom")}`}
									{" · "}
									{a.model
										? t("botAdvisor.model", { model: a.model })
										: t("botAdvisor.noModel")}
								</span>
							}
							trailing={
								<>
									{a.custom && (
										<Button
											size="sm"
											variant="ghost"
											disabled={put.isPending}
											onClick={() => put.mutate(null)}
										>
											{t("botAdvisor.reset")}
										</Button>
									)}
									<Toggle
										checked={on ?? false}
										hideLabel
										label={t("botAdvisor.switch")}
										disabled={put.isPending}
										onChange={(v) => put.mutate(v)}
									/>
								</>
							}
						/>
					</GroupList>
				)
			)}
			<ErrorText error={put.error} />
			<GroupNote>{t("botAdvisor.hint")}</GroupNote>
		</Group>
	);
}
