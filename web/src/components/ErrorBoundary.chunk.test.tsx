/**
 * 分块加载失败（Vite 在动态 import 失败时派发 `vite:preloadError`）：错误边界说明原因、不贴浏览器原文；
 * 其它渲染异常照旧显示通用标题与错误原文。
 */
import { render, screen } from "@testing-library/react";
import { beforeAll, describe, expect, it, vi } from "vitest";
import i18n from "../i18n";
import { installChunkLoadTracking } from "../lib/chunk-load";
import { ErrorBoundary } from "./ErrorBoundary";

function Thrower({ error }: { error: Error }): never {
	throw error;
}

function failChunk(error: Error) {
	const e = Object.assign(
		new Event("vite:preloadError", { cancelable: true }),
		{ payload: error },
	);
	window.dispatchEvent(e);
}

describe("ErrorBoundary 分块加载失败", () => {
	beforeAll(() => installChunkLoadTracking());

	it("Vite 报告过的加载失败：显示「界面没能加载」与原因，不贴浏览器原文", () => {
		vi.spyOn(console, "error").mockImplementation(() => {});
		const error = new TypeError("Importing a module script failed.");
		failChunk(error);
		render(
			<ErrorBoundary>
				<Thrower error={error} />
			</ErrorBoundary>,
		);
		expect(screen.getByText(i18n.t("crash.chunkTitle"))).toBeInTheDocument();
		expect(screen.getByText(i18n.t("crash.chunkBody"))).toBeInTheDocument();
		expect(screen.queryByText(error.message)).toBeNull();
	});

	it("其它异常：通用标题并显示错误原文", () => {
		vi.spyOn(console, "error").mockImplementation(() => {});
		failChunk(new TypeError("另一个加载失败"));
		const error = new Error("渲染出错");
		render(
			<ErrorBoundary>
				<Thrower error={error} />
			</ErrorBoundary>,
		);
		expect(screen.getByText(i18n.t("crash.title"))).toBeInTheDocument();
		expect(screen.getByText("渲染出错")).toBeInTheDocument();
	});
});
