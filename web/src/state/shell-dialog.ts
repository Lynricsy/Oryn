/**
 * 从会随时消失的地方（侧栏、列表、转录里的卡片、随断点更换的页头）打开、又能写长内容的弹窗：由 `ShellDialogs` 在 AppShell 里渲染，
 * 打开它的那一行、那一节不在了，弹窗与写到一半的内容仍在。
 */
import { createStore } from "zustand/vanilla";
import type { ScheduleTarget } from "../components/schedule/ScheduleDialog";

export type ShellDialog =
	| { kind: "newSpace" }
	| { kind: "newRoom" }
	| { kind: "followUps" }
	| { kind: "schedule"; scheduleId?: string; target: ScheduleTarget };

export const shellDialogStore = createStore<{ dialog: ShellDialog | null }>(
	() => ({ dialog: null }),
);

export function openShellDialog(dialog: ShellDialog): void {
	shellDialogStore.setState({ dialog });
}

/** 只关 `dialog` 这一个：它的应答晚到时，打开着的可能已经是另一个。 */
export function closeShellDialog(dialog: ShellDialog): void {
	shellDialogStore.setState((s) =>
		s.dialog === dialog ? { dialog: null } : s,
	);
}
