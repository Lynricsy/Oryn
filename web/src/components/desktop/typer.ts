/**
 * 软键盘打字。桌面是美式键位，汉字、表情没有键可按：VNC 服务端拿十几个空键位轮流顶替，
 * 远端程序读得稍慢，前面的字就变成后面的。所以这些字放进远端剪贴板再粘贴，打完把原来的内容放回去。
 * - 远端取走之前后面的键先排着：回车不会抢在字前面，下一段字也不会把这一段顶掉。
 * - 排着的几段字并成一段一起贴。
 */
import { KEYSYM } from "./keysym";

/** 字交出去以后，给程序一点时间插进去，再发后面的键 */
const SETTLE_MS = 80;
/** 停手这么久才还原剪贴板：有的程序粘贴时会分几次来读 */
export const RESTORE_MS = 1200;
/** 交出控制或手动粘贴之前最多等这么久让字打完，远端一直不来取也要放行。 */
export const FINISH_MS = 1000;

export interface TyperHost {
	/** `down` 省略 = 按下再抬起 */
	key(keysym: number, down?: boolean): void;
	/** 放进远端剪贴板；发不出去时返回 null，否则等到远端取走（或等不到了）才完成 */
	offer(text: string): Promise<void> | null;
	/** 归还远端剪贴板。旧版桌面依赖网页记下的文字，新版由桌面自己保管所有格式。 */
	restore(text: string | null): void;
	/** 远端剪贴板里现在是什么；不知道时为 null */
	clipboard(): string | null;
	/** 当前窗口是终端：粘贴键是 Ctrl+Shift+V */
	terminal(): boolean;
}

type Job = { text: string } | { sym: number; down?: boolean };

/** 只在手动粘贴等软键盘收尾时接管硬件输入；结束时恢复原处理器。 */
export type PauseInput = (
	enqueue: (send: () => void) => void,
) => (cancelled: boolean) => void;

export class Typer {
	#jobs: Job[] = [];
	#busy = false;
	#waiting?: { actions: (() => void)[]; resume?: (cancelled: boolean) => void };
	/** 正在打的这一轮；`#busy` 时才有意义 */
	#draining = Promise.resolve();
	#restore: {
		text: string | null;
		timer?: ReturnType<typeof setTimeout>;
	} | null = null;

	readonly #host: TyperHost;

	constructor(host: TyperHost) {
		this.#host = host;
	}

	key(sym: number, down?: boolean): void {
		if (this.#waiting) {
			this.#waiting.actions.push(() => this.key(sym, down));
			return;
		}
		this.#jobs.push({ sym, down });
		this.#run();
	}

	text(text: string): void {
		if (this.#waiting) {
			this.#waiting.actions.push(() => this.text(text));
			return;
		}
		const last = this.#jobs.at(-1);
		if (last && "text" in last) last.text += text;
		else this.#jobs.push({ text });
		this.#run();
	}

	/** 远端剪贴板换成了别的（主人复制、发送了新内容）：不再还原旧的 */
	forget(): void {
		clearTimeout(this.#restore?.timer);
		this.#restore = null;
	}

	/** 先归还再粘贴。只让第一下粘贴启动等待，其间的粘贴、按键和点击共享顺序。 */
	paste(send: () => void, pause?: PauseInput): void {
		if (this.#waiting) {
			this.#waiting.actions.push(send);
			return;
		}
		const pending = this.finish();
		if (!pending) {
			send();
			return;
		}
		const actions: (() => void)[] = [];
		const waiting = { actions, resume: pause?.((fn) => actions.push(fn)) };
		this.#waiting = waiting;
		void pending.then(() => {
			if (this.#waiting !== waiting) return;
			send();
			// GTK 等程序异步取剪贴板。等候期间积压的回车若和 V 一起发，仍会先插进去。
			setTimeout(() => {
				if (this.#waiting !== waiting) return;
				this.#waiting = undefined;
				waiting.resume?.(false);
				for (const action of actions) action();
			}, SETTLE_MS);
		});
	}

	cancelPaste(): void {
		const waiting = this.#waiting;
		if (!waiting) return;
		this.#waiting = undefined;
		waiting.resume?.(true);
		this.#returnClipboard();
	}

	/** 会话没了 */
	stop(): void {
		this.forget();
		this.cancelPaste();
		this.#jobs = [];
	}

	/** 交出控制之前：排着的打完，马上放回原来的内容。要等时返回 Promise，超过上限的不再打 */
	finish(): Promise<void> | null {
		if (this.#busy) return this.#finish();
		this.#returnClipboard();
		return null;
	}

	/** 这就要发不出去了：不再等，没打的丢掉，放回原来的内容 */
	cut(): void {
		if (this.#waiting) this.cancelPaste();
		else this.#returnClipboard();
	}

	#returnClipboard(): void {
		this.#jobs = [];
		const held = this.#restore;
		this.forget();
		if (held) this.#host.restore(held.text);
	}

	async #finish(): Promise<void> {
		let timer: ReturnType<typeof setTimeout> | undefined;
		const limit = new Promise<void>((done) => {
			timer = setTimeout(done, FINISH_MS);
		});
		await Promise.race([this.#draining, limit]);
		clearTimeout(timer);
		this.#returnClipboard();
	}

	#run(): void {
		if (!this.#busy) this.#draining = this.#drain();
	}

	async #drain(): Promise<void> {
		this.#busy = true;
		for (let job = this.#jobs.shift(); job; job = this.#jobs.shift()) {
			if ("sym" in job) this.#host.key(job.sym, job.down);
			else await this.#paste(job.text);
		}
		this.#busy = false;
	}

	async #paste(text: string): Promise<void> {
		clearTimeout(this.#restore?.timer);
		this.#restore ??= { text: this.#host.clipboard() };
		const taken = this.#host.offer(text);
		if (!taken) return this.forget();
		const shift = this.#host.terminal();
		this.#host.key(KEYSYM.Control_L, true);
		if (shift) this.#host.key(KEYSYM.Shift_L, true);
		this.#host.key(shift ? 0x56 : 0x76);
		if (shift) this.#host.key(KEYSYM.Shift_L, false);
		this.#host.key(KEYSYM.Control_L, false);
		await taken;
		await new Promise((done) => setTimeout(done, SETTLE_MS));
		const held = this.#restore;
		if (!held) return;
		held.timer = setTimeout(() => {
			this.#restore = null;
			this.#host.restore(held.text);
		}, RESTORE_MS);
	}
}
