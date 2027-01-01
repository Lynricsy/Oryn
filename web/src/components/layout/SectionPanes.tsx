/**
 * 四个分区侧栏的滑动轨道：四个槽位并排，内容首次进入后保留，切换只改轨道的 `translate`（`--section-i`，200ms；减少动态时
 * 轨道不滑、新分区 150ms 淡入，见 index.css 的 `.section-track`）。DOM 不卸载，所以滚动位置、分组展开都保留。
 * 非当前的 pane 带 `inert` + `aria-hidden`：不可聚焦、读屏忽略。
 * 视觉滑动与底板同一帧启动，快照和数据订阅在路由提交时更新，慢页不会挡住触摸反馈。
 */
import {
	type CSSProperties,
	memo,
	type ReactNode,
	useContext,
	useState,
} from "react";
import { useTranslation } from "react-i18next";
import { useBotWorkersReveal } from "../../lib/bot-workers";
import {
	SECTION_LABEL_KEYS,
	SECTION_ORDER,
	type SectionId,
} from "../../lib/sections";
import { useUi } from "../../state/ui";
import { AssistantPane } from "./AssistantPane";
import { HoverCardHost } from "./hover-card/HoverCardHost";
import { MorePane } from "./MorePane";
import { ProjectsPane } from "./ProjectsPane";
import {
	PhoneBotsPane,
	PhoneMorePane,
	PhoneProjectsPane,
} from "./phone/PhonePanes";
import { PhoneThreadsPane } from "./phone/PhoneThreads";
import { ThreadsPane } from "./ThreadsPane";
import { SectionPreview, useSection } from "./useSection";

const Pane = memo(function Pane({
	id,
	active,
	phone,
}: {
	id: SectionId;
	active: boolean;
	phone: boolean;
}): ReactNode {
	// 助手侧栏还承接跨区的「展开并滚入视野」操作，不能等切换完才订阅它。
	const reveal = useBotWorkersReveal();
	const [visited, setVisited] = useState(active);
	if (!visited) {
		if (!active && !(id === "assistant" && reveal)) return null;
		setVisited(true);
	}
	if (phone) {
		switch (id) {
			case "threads":
				return <PhoneThreadsPane active={active} />;
			case "assistant":
				return <PhoneBotsPane active={active} />;
			case "projects":
				return <PhoneProjectsPane active={active} />;
			case "more":
				return <PhoneMorePane active={active} />;
		}
	}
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

/** `phone`：手机整页侧栏的画法（按块、大图标）。 */
export function SectionPanes({
	phone = false,
}: {
	phone?: boolean;
}): ReactNode {
	const { t } = useTranslation();
	const section = useSection();
	const picked = useUi((s) => s.phoneSection);
	const preview = useContext(SectionPreview);
	const selected = picked ?? preview ?? section;
	return (
		<HoverCardHost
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
							<Pane id={id} active={id === (picked ?? section)} phone={phone} />
						</section>
					);
				})}
			</div>
		</HoverCardHost>
	);
}
