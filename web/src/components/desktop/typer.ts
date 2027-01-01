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

export interface TyperHost {
	/** `down` 省略 = 按下再抬起 */
	key(keysym: number, down?: boolean): void;
	/** 放进远端剪贴板；发不出去时返回 null，否则等到远端取走（或等不到了）才完成 */
	offer(text: string): Promise<void> | null;
	/** 远端剪贴板里现在是什么；不知道时为 null */
	clipboard(): string | null;
	/** 当前窗口是终端：粘贴键是 Ctrl+Shift+V */
	terminal(): boolean;
}

type Job = { text: string } | { sym: number; down?: boolean };

export class Typer {
	#jobs: Job[] = [];
	#busy = false;
	#restore: {
		text: string | null;
		timer?: ReturnType<typeof setTimeout>;
	} | null = null;

	readonly #host: TyperHost;

	constructor(host: TyperHost) {
		this.#host = host;
	}

	key(sym: number, down?: boolean): void {
		this.#jobs.push({ sym, down });
		void this.#drain();
	}

	text(text: string): void {
		const last = this.#jobs.at(-1);
		if (last && "text" in last) last.text += text;
		else this.#jobs.push({ text });
		void this.#drain();
	}

	/** 远端剪贴板换成了别的（主人复制、发送了新内容）：不再还原旧的 */
	forget(): void {
		clearTimeout(this.#restore?.timer);
		this.#restore = null;
	}

	/** 会话没了 */
	stop(): void {
		this.#jobs = [];
		this.forget();
	}

	async #drain(): Promise<void> {
		if (this.#busy) return;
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
			if (held.text !== null) void this.#host.offer(held.text);
		}, RESTORE_MS);
	}
}
