/**
 * 桌面壳的本机 Agent（bridge ≥ 18）：状态来自壳（`host.desktop.localAgent`），壳推来 `localAgent` 事件后重取，
 * 并让 runner 列表失效（本机 runner 上线 / 下线、首次登记都会改变它）。浏览器、移动壳与旧桌面壳为 null。
 */
import { useQueryClient } from "@tanstack/react-query";
import { useCallback, useEffect, useState } from "react";
import { qk } from "../api/queries";
import { host, type LocalAgentInfo, type PickedFolder } from "./host";

export interface LocalAgent {
	/** 还没取到时为 null。 */
	info: LocalAgentInfo | null;
	/** 打开 / 关闭；结果写回 `info`，拒绝交给调用方。 */
	setEnabled(on: boolean): Promise<LocalAgentInfo>;
	/** 系统文件夹选择框；取消为 null。 */
	pickFolder(): Promise<PickedFolder | null>;
}

export function useLocalAgent(): LocalAgent | null {
	const la = host.desktop?.localAgent ?? null;
	const qc = useQueryClient();
	const [info, setInfo] = useState<LocalAgentInfo | null>(null);

	useEffect(() => {
		if (!la) return;
		let live = true;
		const refresh = () =>
			la.info().then(
				(r) => {
					if (live) setInfo(r);
				},
				(e) => console.warn("[local-agent] info failed", e),
			);
		void refresh();
		const off = host.onLocalAgent(() => {
			void refresh();
			void qc.invalidateQueries({ queryKey: qk.runners });
		});
		return () => {
			live = false;
			off();
		};
	}, [la, qc]);

	const setEnabled = useCallback(
		async (on: boolean) => {
			if (!la) throw new Error("local agent unavailable");
			const r = await la.setEnabled(on);
			setInfo(r);
			void qc.invalidateQueries({ queryKey: qk.runners });
			return r;
		},
		[la, qc],
	);

	const pickFolder = useCallback(
		async () => (la ? la.pickFolder() : null),
		[la],
	);

	return la ? { info, setEnabled, pickFolder } : null;
}
