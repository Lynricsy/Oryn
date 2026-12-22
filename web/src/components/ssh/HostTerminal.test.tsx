/**
 * SSH 主机终端的粘贴：与线程终端共用 `confirmPaste`——单行直接粘贴进 PTY，多行进预览（显示主机名）。
 * 回归：粘贴确认上线后 SSH 终端没设粘贴处理，原生粘贴与 Ctrl+Shift+V 被整个吞掉。
 */
import { act, render, screen } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import type { SshHost } from "../../api/ssh-queries";
import { PasteConfirmHost } from "../terminal/PasteConfirm";
import { settlePaste } from "../terminal/paste";
import * as xterm from "../terminal/xterm";
import HostTerminal from "./HostTerminal";

afterEach(() => {
	act(() => {
		settlePaste("cancel", "");
	});
	vi.unstubAllEnvs();
	vi.unstubAllGlobals();
	vi.restoreAllMocks();
});

function mountHost() {
	vi.stubEnv("VITE_MOCK", "1");
	vi.stubGlobal(
		"ResizeObserver",
		class {
			observe() {}
			disconnect() {}
		},
	);
	const pty: string[] = [];
	let onPaste: ((text: string) => void) | null = null;
	vi.spyOn(xterm, "createXterm").mockImplementation(() => ({
		cols: 80,
		rows: 24,
		write: vi.fn(),
		reset: vi.fn(),
		resize: vi.fn(),
		dispose: vi.fn(),
		text: () => "",
		mount: vi.fn(),
		bracketedPaste: () => false,
		paste: (text: string) => void pty.push(text.replace(/\r?\n/g, "\r")),
		setPasteHandler: (handler: ((text: string) => void) | null) => {
			onPaste = handler;
		},
	}));
	render(
		<>
			<PasteConfirmHost />
			<HostTerminal host={{ id: "h1", name: "prod-db" } as SshHost} />
		</>,
	);
	return {
		pty,
		paste: (text: string) => act(() => onPaste?.(text)),
	};
}

describe("SSH 终端粘贴", () => {
	it("单行直接粘贴进 PTY", () => {
		const { pty, paste } = mountHost();
		paste("uptime");
		expect(pty).toEqual(["uptime"]);
		expect(screen.queryByTestId("paste-insert")).toBeNull();
	});

	it("多行进预览（目标是主机名），默认插入不写 CR/LF", () => {
		const { pty, paste } = mountHost();
		paste("cd /srv\nrm -rf cache");
		expect(screen.getByText("粘贴到「prod-db」")).toBeInTheDocument();
		expect(screen.getByTestId("paste-insert")).toBeDisabled();
		expect(pty.join("")).not.toMatch(/[\r\n]/);
	});
});
