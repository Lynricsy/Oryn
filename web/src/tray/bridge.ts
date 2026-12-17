/**
 * 托盘面板与壳之间的桥（Windows / macOS，壳 `traypanel.rs`）：`tray_state` 读状态、`tray_action` 发固定操作，
 * 状态变化时壳推 `{type: "tray", state}`。类型与壳的 `TrayPanelState` 一致（字段 camelCase）。
 */
import type { FloatSurface } from "../lib/float-surface";
import {
	findInvoke,
	HOST_EVENT,
	type HostPanelStatus,
	type HostStatusItem,
} from "../lib/host";

export interface TrayState {
	lang: string;
	version: string;
	/** 主窗口里的 Oryn 页面已握手。 */
	connected: boolean;
	/** 已配对服务器的主机名。 */
	server: string | null;
	awaiting: number;
	unread: number;
	/** 旧页面（bridge < 19）只给这些：面板据此拼出待处理与未读两组。 */
	items: HostStatusItem[];
	panel: HostPanelStatus | null;
	/** 已下载、待重启安装的版本。 */
	update: string | null;
	quickShortcut: string | null;
	surface: FloatSurface;
}

export type TrayAction =
	| { kind: "openThread"; threadId: string }
	| { kind: "quick" }
	| { kind: "newThread" }
	| { kind: "openMain" }
	| { kind: "settings" }
	| { kind: "update" }
	| { kind: "changeServer" }
	| { kind: "quit" }
	| { kind: "dismiss" }
	| { kind: "resize"; height: number };

function call<T>(cmd: string, args?: Record<string, unknown>): Promise<T> {
	const fn = findInvoke(window);
	if (!fn) return Promise.reject(new Error("Tauri IPC is not available"));
	return fn<T>(cmd, args);
}

export function fetchState(): Promise<TrayState> {
	return call<TrayState>("tray_state");
}

/** 发一个操作；拒绝只记日志（面板没有地方显示错误）。 */
export function act(action: TrayAction): void {
	call<void>("tray_action", { action }).catch((e: unknown) =>
		console.warn(`[tray] ${action.kind} failed`, e),
	);
}

/** 订阅壳推来的状态；返回取消订阅。 */
export function onState(cb: (s: TrayState) => void): () => void {
	const listener = (ev: Event) => {
		const d = (ev as CustomEvent<unknown>).detail as {
			type?: unknown;
			state?: TrayState;
		} | null;
		if (d?.type === "tray" && d.state) cb(d.state);
	};
	window.addEventListener(HOST_EVENT, listener);
	return () => window.removeEventListener(HOST_EVENT, listener);
}
