/**
 * 用户消息药丸的渲染环境（`UserTokenEnv`）：消息之外、认记号时要用的信息，转录与排队条按线程提供一次。
 * - `repo`：线程所属项目绑定的 GitHub 仓库（`owner/repo`）；同仓库的 PR / issue 标签只写 `#N`，不同仓库写 `仓库名#N`
 *   （同输入框 `#` 引用菜单的规则）；
 * - `modelName`：中央模型目录（`useModelCatalog`）里的显示名，模型药丸据此写 `Opus 5.5` 而不是 id；
 * - `labels`：Git 改动提及的短标签文案（与输入框 `@` 占位同一组 i18n 文案）；
 * - `threadTitle`：线程提及 `thread://<id>` 的标签取线程索引里的现标题（渲染时读一次，不订阅索引：标题少变，
 *   订阅会让每次索引推送都重算整个转录）。
 * 分享页（只读、匿名）不读项目列表与模型目录：PR / issue 一律写全，模型名由 id 规整。
 */
import { useQuery } from "@tanstack/react-query";
import { createContext, useMemo } from "react";
import { useTranslation } from "react-i18next";
import { api, unwrap } from "../../api/client";
import {
	findCatalogModel,
	useModelCatalog,
} from "../../api/model-catalog-queries";
import { qk } from "../../api/queries";
import { mentionLabels } from "../../lib/mentions";
import type { UserTokenEnv } from "../../lib/user-tokens";
import { indexStore } from "../../state/stores";

const threadTitle = (id: string) => indexStore.getState().threads[id]?.title;

export const TokenEnvContext = createContext<UserTokenEnv>({});

/** 线程的药丸渲染环境；`projectId` 为 undefined（没有项目或只读）时不读项目列表，`catalog` 为假时不读模型目录。 */
export function useTokenEnv(
	projectId: string | null | undefined,
	catalog: boolean,
): UserTokenEnv {
	const { t } = useTranslation();
	const repo = useQuery({
		queryKey: qk.projects,
		queryFn: () => unwrap(api.GET("/api/v1/projects")),
		staleTime: 30_000,
		enabled: !!projectId,
		select: (d) => d.projects.find((p) => p.id === projectId)?.github?.fullName,
	}).data;
	const models = useModelCatalog(catalog).data;
	return useMemo(
		() => ({
			repo,
			modelName: models
				? (selector: string) => findCatalogModel(models, selector)?.name
				: undefined,
			labels: mentionLabels(t),
			threadTitle,
		}),
		[repo, models, t],
	);
}
