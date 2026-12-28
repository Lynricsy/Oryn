/** 手机面板里的 Profile 一页：出口不支持时点不进去，说明不常驻、点了才说。 */
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { cleanup, fireEvent, render, screen } from "@testing-library/react";
import { MemoryRouter } from "react-router";
import { afterEach, expect, it, vi } from "vitest";
import i18n from "../../i18n";
import { useOrbProfileChoice } from "./ProfileMenu";
import { ProfilePage } from "./ProfilePages";

const onEgress = vi.fn();

function Page() {
	const choice = useOrbProfileChoice("orb-page");
	return (
		<ProfilePage
			page="profile"
			orbId="orb-page"
			current={undefined}
			proxy={{
				choice: "follow",
				effective: { mode: "direct", source: "default" },
				applied: false,
				supported: false,
			}}
			browserRunning
			choice={choice}
			onSave={() => {}}
			saving={false}
			onEgress={onEgress}
			close={() => {}}
		/>
	);
}

afterEach(() => {
	cleanup();
	vi.unstubAllGlobals();
});

it("镜像不支持出口：那一行写「不支持」且点不进去；没用 Profile 时点当前那张卡才说登录态留在哪", async () => {
	vi.stubGlobal(
		"fetch",
		vi.fn(async () => Response.json({ profiles: [], proxies: [] })),
	);
	render(
		<QueryClientProvider client={new QueryClient()}>
			<MemoryRouter>
				<Page />
			</MemoryRouter>
		</QueryClientProvider>,
	);
	const egress = screen.getByTestId("desktop-sheet-egress");
	expect(egress).toHaveTextContent(i18n.t("deskPanel.egress.unsupportedShort"));
	fireEvent.click(egress);
	expect(onEgress).not.toHaveBeenCalled();

	const note = i18n.t("deskPanel.card.noneHint");
	expect(screen.queryByText(note)).toBeNull();
	const card = screen.getByTestId("desktop-sheet-current");
	fireEvent.click(card);
	expect(card).toHaveTextContent(note);
	fireEvent.click(card);
	expect(screen.queryByText(note)).toBeNull();
});
