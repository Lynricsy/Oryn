const DEVICE_KEY = "oryn.composer-device";

let device: string | null = null;

/** 本浏览器的设备 id（存在 localStorage；不可用时本页随机一个）。 */
export function composerDeviceId(): string {
	if (device) return device;
	try {
		device = localStorage.getItem(DEVICE_KEY);
	} catch {
		device = null;
	}
	if (!device || !/^[A-Za-z0-9_-]{1,64}$/.test(device)) {
		device = `d${Math.random().toString(36).slice(2, 12)}${Date.now().toString(36)}`;
		try {
			localStorage.setItem(DEVICE_KEY, device);
		} catch {
			// 隐私模式等：本页内保持同一个 id
		}
	}
	return device;
}

/** 仅测试用。 */
export function resetComposerDevice(): void {
	device = null;
}
