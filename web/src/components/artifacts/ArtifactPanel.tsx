/**
 * 右面板的 Artifacts 标签（计划 M14 2.4）：一行工具条（`h-11`，`role="toolbar"`）——左侧是 artifact 切换菜单
 * （类型图标 + 标题，列出该线程的全部），右侧是查看器的版本历史 / 重新加载 / 在浏览器中打开（面板窄于 520 时收进更多菜单）与放大按钮。
 * 放大：三栏布局（`canMax`）下是原位最大化 / 还原（与标签条的最大化同一个 `panelMax`，转录保持挂载，查看器不重建），
 * 最大化时查看器的 `Esc` 链末端是还原；整页（`/artifacts/<id>`，带评论面板）改由更多菜单的「在整页打开」进入。
 * 不能原位最大化（窄屏同级面板、双段视口）时放大按钮仍跳整页。
 * 下面是 `ArtifactViewer variant="panel"`。工具条与查看器顶栏合成一行（切换菜单换掉查看器的图标与标题），
 * 查看器的更多菜单里「打开线程」不指向本线程。
 * 选中项（`artifactSel`）不在该线程的列表里时取最近更新的一个。
 * 评论（3.3）：面板里的查看器有选择 / 评论两个模式按钮、新建评论与页面上的图钉，但不放评论面板；看完整评论串去整页。
 * 选中元素（3.5）：选择模式下选中的元素写进本线程的输入区草稿（`artifactSelection`），输入区上方出引用条；
 * 清除选中、切走 artifact（查看器按 artifact 重建）、关掉面板（卸载）时置空。
 */
import type { ReactNode } from "react";
import { useTranslation } from "react-i18next";
import { useNavigate } from "react-router";
import { useThreadArtifacts } from "../../api/artifact-queries";
import { kindIcon } from "../../lib/artifacts/kinds";
import {
	patchComposerDraft,
	useComposerDraft,
} from "../../state/composer-drafts";
import { uiStore, useUi } from "../../state/ui";
import { Icon } from "../ui/icons";
import { EmptyState, IconButton, Menu } from "../ui/primitives";
import { LoadError, Skeleton } from "../ui/QueryState";
import { ArtifactViewer } from "./ArtifactViewer";

const togglePanelMax = () => uiStore.getState().togglePanelMax();

export default function ArtifactPanel({
	threadId,
	canMax = false,
}: {
	threadId: string;
	/** 面板能原位最大化（三栏布局里的右面板）：放大按钮切换 `panelMax`，不跳整页。 */
	canMax?: boolean;
}): ReactNode {
	const { t } = useTranslation();
	const navigate = useNavigate();
	const list = useThreadArtifacts(threadId);
	const sel = useUi((s) => s.artifactSel[threadId]);
	const max = useUi((s) => canMax && s.panelMax);
	const items = list.data ?? [];
	// 选中项不在列表里时取最近更新的一个（列表按更新时间倒序）；列表还没回来或为空时仍按选中项显示，
	// 查看器自己给出加载、已删除或不在了的状态
	const currentId = items.find((a) => a.id === sel)?.id ?? items[0]?.id ?? sel;
	const selectionHeld = useComposerDraft(
		threadId,
		(d) => !!currentId && d.artifactSelection?.artifactId === currentId,
	);

	if (!currentId) {
		if (!list.data)
			return (
				<div className="p-3">
					{list.error ? (
						<LoadError query={list} />
					) : (
						<Skeleton variant="block" height={320} />
					)}
				</div>
			);
		return <EmptyState icon="shapes" title={t("artifacts.panel.empty")} />;
	}

	const openPage = () => navigate(`/artifacts/${currentId}`);
	const shown = items.find((a) => a.id === currentId);
	// 列表里还没有它（刚建好、还在加载）时用查看器自己的标题
	const lead = shown && (
		<Menu
			align="left"
			className="min-w-0"
			items={items.map((a) => ({
				key: a.id,
				label: a.title,
				icon: kindIcon(a.kind),
				checked: a.id === currentId,
				onSelect: () => uiStore.getState().openArtifact(threadId, a.id),
			}))}
			trigger={(p) => (
				<button
					type="button"
					data-testid="artifact-switch"
					title={t("artifacts.panel.switch")}
					className="flex h-7 min-w-0 max-w-full items-center gap-1.5 rounded-md px-1.5 font-semibold text-sm hover:bg-hover"
					{...p}
				>
					<Icon
						name={kindIcon(shown.kind)}
						size={15}
						className="shrink-0 text-faint"
					/>
					<span className="truncate">{shown.title}</span>
					<Icon name="chevronDown" size={12} className="shrink-0 text-faint" />
				</button>
			)}
		/>
	);
	return (
		<div data-testid="artifact-panel" className="h-full">
			<ArtifactViewer
				// 换 artifact 即重建：帧、提示条都属于那一个
				key={currentId}
				artifactId={currentId}
				variant="panel"
				lead={lead}
				threadId={threadId}
				onSelection={(s) =>
					patchComposerDraft(threadId, { artifactSelection: s })
				}
				selectionHeld={selectionHeld}
				onBack={max ? togglePanelMax : undefined}
				onOpenPage={canMax ? openPage : undefined}
				actions={
					canMax ? (
						<IconButton
							icon={max ? "minimize" : "maximize"}
							box="sm"
							size={14}
							label={max ? t("rightPanel.restore") : t("rightPanel.maximize")}
							active={max}
							onClick={togglePanelMax}
						/>
					) : (
						<IconButton
							icon="maximize"
							box="sm"
							size={14}
							label={t("artifacts.panel.expand")}
							onClick={openPage}
						/>
					)
				}
			/>
		</div>
	);
}
