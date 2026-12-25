/** 复制按钮：写进剪贴板才说「已复制」；普通 http 下改走旧的复制命令；都不行时给出原文手动复制。 */
import { fireEvent, render, screen } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import i18n from "../../i18n";
import { CopyButton } from "./CopyButton";

const t = i18n.t.bind(i18n);

function clipboard(value: unknown) {
	Object.defineProperty(navigator, "clipboard", { configurable: true, value });
}

afterEach(() => {
	Reflect.deleteProperty(navigator, "clipboard");
	Reflect.deleteProperty(document, "execCommand");
});

const click = () => {
	render(<CopyButton text="K7QF-2M9X" label="复制配对码" />);
	fireEvent.click(screen.getByRole("button", { name: "复制配对码" }));
};

it("写进去了显示已复制", async () => {
	const writeText = vi.fn(async () => {});
	clipboard({ writeText });
	click();
	expect(await screen.findByText(t("common.copied"))).toBeVisible();
	expect(writeText).toHaveBeenCalledWith("K7QF-2M9X");
});

it("没有 Clipboard API（普通 http）时用复制命令", async () => {
	clipboard(undefined);
	let copied = "";
	Object.assign(document, {
		execCommand: () => {
			copied = (document.activeElement as HTMLTextAreaElement).value;
			return true;
		},
	});
	click();
	expect(await screen.findByText(t("common.copied"))).toBeVisible();
	expect(copied).toBe("K7QF-2M9X");
});

it.each([
	["浏览器拒绝", { writeText: () => Promise.reject(new Error("denied")) }],
	["两种办法都没有", undefined],
])("%s：说明没复制上并给出原文，不说已复制", async (_, api) => {
	clipboard(api);
	click();
	const box = await screen.findByRole("textbox", {
		name: t("common.copyText"),
	});
	expect(box).toHaveValue("K7QF-2M9X");
	expect(box).toHaveFocus();
	expect(screen.getByRole("alert")).toHaveTextContent(
		t("common.copyFailedTitle"),
	);
	expect(screen.queryByText(t("common.copied"))).toBeNull();
});
