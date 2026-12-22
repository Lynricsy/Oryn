/** 信息面板的可展开行：展开后把明细滚进可视区，减少动效时不平滑滚。 */
import { fireEvent, render, screen } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import { InfoRow } from "./info-parts";

afterEach(() => {
	delete document.documentElement.dataset.motion;
	vi.unstubAllGlobals();
});

it.each([
	["reduce", "auto"],
	["full", "smooth"],
])("动效 %s：展开时用 %s 滚动", (motion, behavior) => {
	const scroll = vi.fn();
	Element.prototype.scrollIntoView = scroll;
	vi.stubGlobal("requestAnimationFrame", (cb: () => void) => cb());
	document.documentElement.dataset.motion = motion;
	render(
		<InfoRow icon="box" title="服务" expanded={false} onToggle={() => {}}>
			明细
		</InfoRow>,
	);
	fireEvent.click(screen.getByRole("button"));
	expect(scroll.mock.lastCall?.[0]).toMatchObject({ behavior });
});
