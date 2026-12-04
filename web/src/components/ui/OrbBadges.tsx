/**
 * M11a 的 orb 徽标：「Docker」（类型声明了 `docker` 特性 / orb 的 `nestedDocker`）与池徽标（`orb.pool`：预热池 orb 标「预热」，
 * M35 的后台预构建 orb 标「预构建」——它不可认领，不算预热）。
 * provider 类型列表、执行位置选择器、信息面板、项目页与统计页的 orb 列表共用，保证同一含义只有一种外观。
 */
import type { ReactNode } from "react";
import { useTranslation } from "react-i18next";
import type { Schemas } from "../../api/client";
import { Badge } from "./data";

/** 类型是否声明了 orb 内可用 Docker。 */
export function typeHasDocker(
	t: Pick<Schemas["OrbType"], "features">,
): boolean {
	return t.features?.includes("docker") ?? false;
}

export function DockerBadge(): ReactNode {
	const { t } = useTranslation();
	return (
		<Badge icon="docker" title={t("accel.dockerHint")}>
			{t("accel.docker")}
		</Badge>
	);
}

export function PoolBadge({
	pool,
}: {
	pool: Schemas["OrbPoolState"];
}): ReactNode {
	const { t } = useTranslation();
	const prebuild = pool === "prebuild";
	return (
		<Badge icon={prebuild ? "hammer" : "warm"} title={t(`accel.pool.${pool}`)}>
			{t(prebuild ? "accel.prebuild.badge" : "accel.warm")}
		</Badge>
	);
}
