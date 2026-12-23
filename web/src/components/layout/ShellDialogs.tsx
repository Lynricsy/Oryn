/** `openShellDialog` 打开的弹窗；挂在 AppShell 里（与 ThreadRowDialogs 并列）。从页面里打开的随换页关掉，侧栏的不随。 */
import { lazy, type ReactNode, Suspense, useEffect, useRef } from "react";
import { useLocation } from "react-router";
import { useStore } from "zustand";
import {
	closeShellDialog,
	type ShellDialog,
	shellDialogStore,
} from "../../state/shell-dialog";

const SpaceDialog = lazy(() =>
	import("../space/SpaceDialog").then((m) => ({ default: m.SpaceDialog })),
);
const CreateRoomDialog = lazy(() =>
	import("../room/RoomDialogs").then((m) => ({ default: m.CreateRoomDialog })),
);
const FollowUpsDialog = lazy(() =>
	import("../assistant/FollowUpsDialog").then((m) => ({
		default: m.FollowUpsDialog,
	})),
);
const ScheduleDialog = lazy(() =>
	import("../schedule/ScheduleDialog").then((m) => ({
		default: m.ScheduleDialog,
	})),
);

const FROM_SIDEBAR: ReadonlySet<ShellDialog["kind"]> = new Set([
	"newSpace",
	"newRoom",
]);

export function ShellDialogs(): ReactNode {
	const dialog = useStore(shellDialogStore, (s) => s.dialog);
	const { pathname } = useLocation();
	const page = useRef(pathname);
	useEffect(() => {
		if (page.current === pathname) return;
		page.current = pathname;
		const { dialog: open } = shellDialogStore.getState();
		if (open && !FROM_SIDEBAR.has(open.kind)) closeShellDialog(open);
	}, [pathname]);
	if (!dialog) return null;
	const close = () => closeShellDialog(dialog);
	const render = () => {
		switch (dialog.kind) {
			case "newSpace":
				return <SpaceDialog onClose={close} />;
			case "newRoom":
				return <CreateRoomDialog open onClose={close} />;
			case "followUps":
				return <FollowUpsDialog onClose={close} />;
			case "schedule":
				return (
					<ScheduleDialog
						scheduleId={dialog.scheduleId}
						target={dialog.target}
						onClose={close}
					/>
				);
		}
	};
	return <Suspense fallback={null}>{render()}</Suspense>;
}
