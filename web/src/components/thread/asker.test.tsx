import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { renderHook } from "@testing-library/react";
import type { ReactNode } from "react";
import { afterEach, describe, expect, it } from "vitest";
import type { Thread } from "../../api/client";
import { identityKeys } from "../../api/identity-queries";
import { indexStore } from "../../state/stores";
import { useAsker } from "./asker";

const ID = "T-asker";

function asker(thread: Partial<Thread>, toolCallId?: string) {
	const client = new QueryClient();
	client.setQueryData(identityKeys.roles, {
		roles: [
			{ role: "smol", name: "阿橘", avatarIcon: "🐱" },
			{ role: "slow", avatarIcon: "🐢" },
			{ role: "default", avatarIcon: "🐶" },
		],
	});
	client.setQueryData(identityKeys.agent, { name: "小欧" });
	indexStore.setState({ threads: { [ID]: { id: ID, ...thread } as Thread } });
	const wrapper = ({ children }: { children: ReactNode }) => (
		<QueryClientProvider client={client}>{children}</QueryClientProvider>
	);
	return renderHook(() => useAsker(ID, toolCallId), { wrapper }).result.current;
}

describe("useAsker：审批是谁想做", () => {
	afterEach(() => indexStore.setState({ threads: {} }));

	it("线程有 role 用它的名字和头像；没起名用内置叫法，默认 role 用默认 Agent 的名字", () => {
		expect(asker({ modelRole: "smol" })).toMatchObject({
			name: "阿橘",
			of: "role",
			identity: { avatarIcon: "🐱" },
		});
		expect(asker({ modelRole: "slow" })?.name).toBe("思考");
		expect(asker({ modelRole: "default" })).toMatchObject({
			name: "小欧",
			of: "role",
		});
		expect(asker({})).toMatchObject({ name: "小欧", of: "agent" });
	});

	it("子 agent 的调用在主对话里找不到：不写成主对话的 role", () => {
		expect(asker({ modelRole: "smol" }, "call_sub")).toBeNull();
	});
});
