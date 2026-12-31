/** 信息栏点开的一层：盖住整栏，返回后焦点回到那一行；换线程就退出。 */
import { fireEvent, render, screen } from "@testing-library/react";
import { expect, it } from "vitest";
import { InfoLayers, InfoRow, useInfoLayer } from "./info-parts";

function Row() {
	return (
		<InfoRow icon="box" title="服务" {...useInfoLayer("services")}>
			明细
		</InfoRow>
	);
}
const panel = (thread: string) => (
	<InfoLayers resetKey={thread} label="信息" compact={false}>
		<Row />
	</InfoLayers>
);

it("点开、返回后焦点回到那一行；换线程就退出", () => {
	const { rerender } = render(panel("a"));
	const row = screen.getByRole("button", { name: "服务" });
	row.focus();
	fireEvent.click(row);
	expect(screen.getByText("明细")).toBeInTheDocument();
	expect(row.closest(".rail-under")).toHaveAttribute("inert");
	fireEvent.click(screen.getByRole("button", { name: "返回" }));
	expect(screen.queryByText("明细")).toBeNull();
	expect(row).toHaveFocus();
	fireEvent.click(row);
	rerender(panel("b"));
	expect(screen.queryByText("明细")).toBeNull();
});
