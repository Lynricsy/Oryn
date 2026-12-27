/** GitHub 没取到时的下一步：没连账号的去连接，其余重试。 */
import type { ReactNode } from "react";
import { useTranslation } from "react-i18next";
import { Link } from "react-router";
import type { Schemas } from "../../../api/client";
import { Button } from "../../../components/ui/primitives";

export function IssueAction({
	issue,
	retry,
}: {
	issue?: Schemas["ProjectRepoPullsIssue"];
	retry: { isPending: boolean; mutate: () => void };
}): ReactNode {
	const { t } = useTranslation();
	return issue?.reason === "not_connected" ? (
		<Link
			to="/settings/git"
			className="font-medium text-accent-ink text-sm hover:underline"
		>
			{t("projectRepo.tags.connect")}
		</Link>
	) : (
		<Button
			size="sm"
			icon="refresh"
			busy={retry.isPending}
			onClick={() => retry.mutate()}
		>
			{t("loadState.retry")}
		</Button>
	);
}
