import { act, render } from "@testing-library/react";
import { useRef } from "react";
import { afterEach, expect, it, vi } from "vitest";
import { pushModal } from "../../lib/modal";
import { useToastPlace } from "./toast-place";

const shown = [1];
function Layer() {
	const ref = useRef<HTMLElement>(null);
	useToastPlace(ref, shown);
	return <section ref={ref} />;
}

afterEach(() => vi.restoreAllMocks());

it("一帧里过渡结束再多次也只量一遍，控件自己的过渡不算", () => {
	const frames: FrameRequestCallback[] = [];
	vi.spyOn(window, "requestAnimationFrame").mockImplementation((run) =>
		frames.push(run),
	);
	const host = document.createElement("div");
	host.innerHTML = '<div aria-modal="true"><button>好</button></div>';
	document.body.append(host);
	const close = pushModal(host);
	const view = render(<Layer />);
	const button = host.querySelector("button") as HTMLElement;
	button.dispatchEvent(new Event("transitionend", { bubbles: true }));
	expect(frames).toHaveLength(0);
	for (let i = 0; i < 5; i++)
		host.dispatchEvent(new Event("transitionend", { bubbles: true }));
	expect(frames).toHaveLength(1);
	act(() => frames[0]?.(0));
	host.dispatchEvent(new Event("animationend", { bubbles: true }));
	expect(frames).toHaveLength(2);
	view.unmount();
	close();
	host.remove();
});
