/** 信息面板的可展开行：展开后把明细滚进可视区，减少动效时不平滑滚。 */
import { fireEvent, render, screen } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import { InfoRow } from "./info-parts";

afterEach(() => {
	delete document.documentElement.dataset.motion;
	vi.unstubAllGlobals();
});

it("减少动效时展开直接滚到位", () => {
	const scroll = vi.fn();
	Element.prototype.scrollIntoView = scroll;
	vi.stubGlobal("requestAnimationFrame", (cb: () => void) => cb());
	document.documentElement.dataset.motion = "reduce";
	render(
		<InfoRow icon="box" title="服务" expanded={false} onToggle={() => {}}>
			明细
		</InfoRow>,
	);
	fireEvent.click(screen.getByRole("button"));
	expect(scroll.mock.lastCall?.[0]).toMatchObject({ behavior: "auto" });
});
