/** 计算「稍后提醒」的目标时间戳（ms）。 */
export function snoozeAt(kind: "1h" | "3h" | "tomorrow" | "week"): number {
	const now = new Date();
	if (kind === "1h") return now.getTime() + 3600_000;
	if (kind === "3h") return now.getTime() + 3 * 3600_000;
	const d = new Date(now);
	d.setHours(9, 0, 0, 0);
	d.setDate(d.getDate() + (kind === "tomorrow" ? 1 : 7));
	return d.getTime();
}
