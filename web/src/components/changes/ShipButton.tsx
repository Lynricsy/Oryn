/**
 * 改动面板的「推送并开 PR」/「推送更新」（M14）：只在线程的项目已绑定 GitHub、且线程不是 runner 线程时出现。
 * 点击向线程发一条固定提示词（`buildShipPrompt`），commit / push / `gh pr create` 都由 agent 完成；
 * 线程已有打开的关联 PR 时改为「推送更新」。发送中禁用，成功后 3 秒内图标换成对勾。
 * 托管项目（M24 阶段 ③）改为「提交并推送到 <基线>」：基线取项目的 baseBranch（服务端自动交付认的也是它），
 * 提示词是 `buildHostedShipPrompt`；线程把提交推上基线后由服务端标为已交付。
 * 关联仓库（M53，`linked`）：项目换成关联项目（决定走 GitHub 还是托管），基线取它的 `baseBranch`，
 * 只看该仓库的 PR，提示词最前面指明在关联仓库的目录里做。主仓库不把关联仓库的 PR 算作「打开的 PR」。
 */
import { type ReactNode, useEffect, useState } from "react";
import { useTranslation } from "react-i18next";
import type { Schemas } from "../../api/client";
import { buildHostedShipPrompt, buildShipPrompt } from "../../lib/ship-prompt";
import { sendGeneratedPrompt } from "../../state/actions";
import { useIndex } from "../../state/stores";
import { useOrbOf, useThreadProject } from "../thread/ThreadHeader";
import { Button, ErrorText } from "../ui/primitives";

const DONE_MS = 3000;

export function ShipButton({
	threadId,
	base,
	linked,
}: {
	threadId: string;
	base?: string;
	/** 改动面板当前选中的关联仓库；省略 = 主仓库 */
	linked?: Schemas["LinkedRepo"];
}): ReactNode {
	const { t } = useTranslation();
	const mainProjectId = useIndex((s) => s.threads[threadId]?.projectId);
	const project = useThreadProject(linked ? linked.projectId : mainProjectId);
	const update = useIndex((s) => {
		const th = s.threads[threadId];
		// 关联仓库：只看它的 PR；主仓库：不算任何关联仓库的 PR
		const repos = linked
			? [linked.repo?.toLowerCase()]
			: (th?.linkedRepos ?? []).map((r) => r.repo?.toLowerCase());
		return (
			th?.pulls?.some(
				(p) =>
					p.state === "open" &&
					repos.includes(p.repo.toLowerCase()) === (linked !== undefined),
			) ?? false
		);
	});
	const orb = useOrbOf(threadId);
	const [sending, setSending] = useState(false);
	const [done, setDone] = useState(false);
	const [error, setError] = useState<unknown>(null);
	useEffect(() => {
		if (!done) return;
		const id = setTimeout(() => setDone(false), DONE_MS);
		return () => clearTimeout(id);
	}, [done]);
	const hosted = project?.hosted === true;
	if ((!hosted && !project?.github?.bound) || orb?.kind === "runner")
		return null;
	const target =
		(linked ? linked.baseBranch : undefined) || project?.baseBranch || "main";
	const dir = linked ? `~/workspace/linked/${linked.mountName}` : undefined;
	const send = async () => {
		setSending(true);
		setError(null);
		try {
			await sendGeneratedPrompt(
				threadId,
				hosted
					? buildHostedShipPrompt(target, dir)
					: buildShipPrompt({ base, update, dir }),
			);
			setDone(true);
		} catch (e) {
			setError(e);
		} finally {
			setSending(false);
		}
	};
	const label = hosted
		? t("changes.ship.hosted", { base: target })
		: update
			? t("changes.ship.update")
			: t("changes.ship.open");
	return (
		<>
			<Button
				size="sm"
				variant="ghost"
				icon={done ? "check" : hosted ? "upload" : "pullRequest"}
				data-testid="ship-button"
				disabled={sending}
				onClick={() => void send()}
			>
				{label}
			</Button>
			<ErrorText error={error} />
		</>
	);
}
