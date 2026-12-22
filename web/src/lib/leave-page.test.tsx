/** 什么算「没保存的内容」：已随写请求存下的、搜索框里的不算；写失败、改了又没存的算。 */
import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { api } from "../api/client";
import { hasUnsavedInput, installEditTracking } from "./leave-page";

let off: () => void;
let status = 200;
const save = (goal: string) =>
	api.PATCH("/api/v1/spaces/{id}", {
		params: { path: { id: "s" } },
		body: { goal },
	});

beforeEach(() => {
	status = 200;
	vi.stubGlobal("fetch", async () => Response.json({}, { status }));
	off = installEditTracking();
	render(
		<>
			<textarea aria-label="目标" />
			<input type="search" aria-label="搜索" />
			<select aria-label="自动保存" onChange={() => void save("x")}>
				<option value="a">a</option>
				<option value="b">b</option>
			</select>
			<select aria-label="手动保存">
				<option value="a">a</option>
				<option value="b">b</option>
			</select>
		</>,
	);
});
afterEach(() => {
	off();
	vi.unstubAllGlobals();
});
const type = (label: string, value: string) =>
	fireEvent.input(screen.getByLabelText(label), { target: { value } });

describe("hasUnsavedInput", () => {
	it("保存成功后不再算；再改、或保存失败仍算；存完才失焦补发的 change 不算改动", async () => {
		const field = screen.getByLabelText("目标");
		type("目标", " 新目标 ");
		expect(hasUnsavedInput()).toBe(true);
		status = 500;
		await save("新目标");
		expect(hasUnsavedInput()).toBe(true);
		status = 200;
		await save("新目标");
		expect(hasUnsavedInput()).toBe(false);
		field.dispatchEvent(new Event("change", { bubbles: true }));
		expect(hasUnsavedInput()).toBe(false);
		type("目标", "又改了");
		await save("别的内容");
		expect(hasUnsavedInput()).toBe(true);
	});

	it("搜索框里的字不算；选了即存的下拉存完不算，没存的算，不受无关写请求影响", async () => {
		type("搜索", "abc");
		expect(hasUnsavedInput()).toBe(false);
		fireEvent.change(screen.getByLabelText("自动保存"), {
			target: { value: "b" },
		});
		await waitFor(() => expect(hasUnsavedInput()).toBe(false));
		fireEvent.change(screen.getByLabelText("手动保存"), {
			target: { value: "b" },
		});
		await new Promise((r) => setTimeout(r, 5));
		await save("无关");
		expect(hasUnsavedInput()).toBe(true);
	});
});
