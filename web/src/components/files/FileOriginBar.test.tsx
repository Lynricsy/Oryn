import { fireEvent, render, screen } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import i18n from "../../i18n";
import { terminalHub } from "../../state/terminals";
import { uiStore } from "../../state/ui";
import { FileOriginBar } from "./FileOriginBar";

const T = "T-origin";
const back = () =>
	screen.queryByRole("button", {
		name: i18n.t("contentSearch.backToTerminal"),
	});

describe("FileOriginBar", () => {
	afterEach(() => {
		uiStore.setState({ fileOrigin: {}, fileSel: {} });
		vi.restoreAllMocks();
	});

	it("从终端来：返回原来的终端与日志位置；另开别的文件后不再显示", () => {
		const keep = vi.spyOn(terminalHub, "keepView").mockReturnValue();
		const activate = vi.spyOn(terminalHub, "activate").mockReturnValue();
		const view = { lines: ["error"], index: 31, offset: 0 };
		const open = () =>
			uiStore
				.getState()
				.openFile(T, "/r/a.ts", 2, { terminal: { id: "t2", view } });
		open();
		const { rerender } = render(<FileOriginBar threadId={T} />);
		fireEvent.click(back() as HTMLElement);
		expect(keep).toHaveBeenCalledWith(T, "t2", view);
		expect(activate).toHaveBeenCalledWith(T, "t2");
		expect(uiStore.getState().panelTab).toBe("terminal");
		open();
		uiStore.getState().openFile(T, "/r/b.ts");
		rerender(<FileOriginBar threadId={T} />);
		expect(back()).toBeNull();
	});

	it("从提交的搜索结果来：说明显示的是当前工作区的版本", () => {
		uiStore.getState().openFile(T, "/r/a.ts", 2, {
			commit: "0123456789".repeat(4),
		});
		render(<FileOriginBar threadId={T} />);
		expect(
			screen.getByText(
				i18n.t("contentSearch.workspaceVersion", { ref: "0123456789" }),
			),
		).toBeVisible();
		expect(back()).toBeNull();
	});
});
