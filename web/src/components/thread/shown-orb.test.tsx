import { act, renderHook } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { Orb } from "../../api/client";
import { useShownOrb } from "../../lib/orb-status";
import { makeOrb } from "../../mock/fixtures";

const TID = "T-0193a1b2-0000-7000-8000-0000000000e2";

function orb(linkDownAt?: number): Orb {
	return { ...makeOrb("orb-shown", [TID], "ready"), linkDownAt };
}

describe("环境断了线不再显示就绪", () => {
	beforeEach(() => {
		vi.useFakeTimers();
	});
	afterEach(() => {
		vi.useRealTimers();
	});

	it("断开几秒后到点自己改成连接中，连上立即恢复", () => {
		const { result, rerender } = renderHook(
			({ o }: { o: Orb }) => useShownOrb(o),
			{ initialProps: { o: orb(Date.now()) } },
		);
		expect(result.current?.state).toBe("ready");
		act(() => {
			vi.advanceTimersByTime(5_001);
		});
		expect(result.current?.state).toBe("connecting");
		rerender({ o: orb() });
		expect(result.current?.state).toBe("ready");
	});
});
