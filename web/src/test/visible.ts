/** jsdom 不排版，也没有 `IntersectionObserver`：观察谁就当它整个露出来了。用 `vi.unstubAllGlobals()` 撤掉。 */
import { vi } from "vitest";

export function stubAllVisible(): void {
	vi.stubGlobal(
		"IntersectionObserver",
		class {
			readonly #cb: (e: { intersectionRatio: number }[]) => void;
			constructor(cb: (e: { intersectionRatio: number }[]) => void) {
				this.#cb = cb;
			}
			observe() {
				queueMicrotask(() => this.#cb([{ intersectionRatio: 1 }]));
			}
			disconnect() {}
		},
	);
}
