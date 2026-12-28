/** 待答卡片的限高：按页头以下、输入框以上剩多少来定。jsdom 不排版，高度由用例给。 */
import { act, render, screen } from "@testing-library/react";
import { useRef } from "react";
import { afterEach, expect, it, vi } from "vitest";
import { useDockRoom } from "./useDockRoom";

const VIEW = 500;
const HEADER = 60;

function Card() {
	const ref = useRef<HTMLDivElement>(null);
	useDockRoom(ref);
	return <div ref={ref} data-dock-card="" data-testid="card" />;
}

const Page = ({ talk }: { talk: boolean }) => (
	<div>
		{talk && <div data-ask-keys="" style={{ scrollPaddingTop: HEADER }} />}
		<div className="glass-dock">
			<div className="dock-body">
				<Card />
			</div>
		</div>
	</div>
);

afterEach(() => vi.restoreAllMocks());

it("对话比卡片晚挂上：挂上后重新量，卡片不伸到页头底下", async () => {
	vi.spyOn(Element.prototype, "getBoundingClientRect").mockImplementation(
		function (this: Element) {
			return new DOMRect(0, 0, 100, this.matches(".glass-dock") ? VIEW : 0);
		},
	);
	const room = () =>
		Number.parseFloat(
			screen.getByTestId("card").style.getPropertyValue("--dock-room"),
		);
	const { rerender } = render(<Page talk={false} />);
	const before = room();
	expect(before).toBeGreaterThan(0);
	rerender(<Page talk />);
	await act(() => new Promise((done) => setTimeout(done, 40)));
	expect(before - room()).toBe(HEADER);
});
