/**
 * 四个分区侧栏的滑动轨道：四个 pane 并排同时挂载，切换只改轨道的 `translate`（`--section-i`，200ms；减少动态时
 * 轨道不滑、新分区 150ms 淡入，见 index.css 的 `.section-track`）。DOM 不卸载，所以滚动位置、分组展开都保留。
 * 非当前的 pane 带 `inert` + `aria-hidden`：不可聚焦、读屏忽略。
 * 视觉滑动与底板同一帧启动，快照和数据订阅在路由提交时更新，慢页不会挡住触摸反馈。
 */
import { type CSSProperties, memo, type ReactNode, useContext } from "react";
import { useTranslation } from "react-i18next";
import {
	SECTION_LABEL_KEYS,
	SECTION_ORDER,
	type SectionId,
} from "../../lib/sections";
import { AssistantPane } from "./AssistantPane";
import { MorePane } from "./MorePane";
import { ProjectsPane } from "./ProjectsPane";
import { ThreadsPane } from "./ThreadsPane";
import { SectionPreview, useSection } from "./useSection";

const Pane = memo(function Pane({
	id,
	active,
}: {
	id: SectionId;
	active: boolean;
}): ReactNode {
	switch (id) {
		case "threads":
			return <ThreadsPane active={active} />;
		case "assistant":
			return <AssistantPane active={active} />;
		case "projects":
			return <ProjectsPane active={active} />;
		case "more":
			return <MorePane active={active} />;
	}
});

export function SectionPanes(): ReactNode {
	const { t } = useTranslation();
	const section = useSection();
	const selected = useContext(SectionPreview) ?? section;
	return (
		<div
			data-testid="section-panes"
			className="relative min-h-0 flex-1 overflow-hidden"
		>
			<div
				className="section-track"
				style={
					{ "--section-i": SECTION_ORDER.indexOf(selected) } as CSSProperties
				}
			>
				{SECTION_ORDER.map((id) => {
					const on = id === selected;
					return (
						<section
							key={id}
							data-testid="section-pane"
							data-section={id}
							data-active={on ? "" : undefined}
							inert={!on}
							aria-hidden={on ? undefined : true}
							aria-label={t(SECTION_LABEL_KEYS[id])}
							className="section-pane flex min-w-0 flex-col"
						>
							<Pane id={id} active={id === section} />
						</section>
					);
				})}
			</div>
		</div>
	);
}
