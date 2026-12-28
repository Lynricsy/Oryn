/**
 * 本机时钟与服务端时钟的差。服务端记下的时刻（如 Core 的 `lastUpdate`）要与本机的「现在」相减时，先用
 * `serverToLocal` 换算到本机时间线，免得本机时钟偏快、偏慢时算出负数或离谱的时长。
 *
 * 取样来自写请求应答的 `Date` 头（见 `api/client.ts`）：写请求不会命中 HTTP 缓存，`Date` 一定是当下的；
 * 每次连接 WebSocket 前都要 `POST /ws-ticket`，所以收到任何实时数据之前已有样本。
 */

let offset: number | undefined;

/**
 * 记一次取样。`Date` 只精确到秒、往返时间也不对称，误差范围内的变化不更新，换算结果因此稳定；
 * 本机时钟被校准过（差值变大）时下一次取样即更正。
 */
export function noteServerDate(
	date: string | null,
	sentAt: number,
	receivedAt: number,
): void {
	const at = date ? Date.parse(date) : Number.NaN;
	const rtt = receivedAt - sentAt;
	if (Number.isNaN(at) || rtt < 0) return;
	const sample = at + 500 - (sentAt + receivedAt) / 2;
	if (Math.abs(sample - (offset ?? 0)) > 500 + rtt / 2) offset = sample;
	else offset ??= 0;
}

/** 服务端时刻换算成本机时间线上的时刻（毫秒）；还没有取样、差多少未知时为 undefined。 */
export function serverToLocal(at: number): number | undefined {
	return offset === undefined ? undefined : at - offset;
}

/** 从服务端时刻 `at` 到本机时刻 `now` 过了多久（毫秒，不出负数）；还没有取样时按两边时钟一致算。 */
export function elapsedSince(at: number, now: number): number {
	return Math.max(0, now + (offset ?? 0) - at);
}

/** 测试用：回到没有取样的状态。 */
export function resetServerClock(): void {
	offset = undefined;
}
