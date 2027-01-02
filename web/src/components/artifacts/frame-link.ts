/**
 * 父页面这一侧的 postMessage 通道：绑定一个 artifact 帧（`iframe`），随机生成 16 位十六进制 `channel`，
 * 帧每次 `load` 后发 `hello` 定下通道；只处理来源正是这个帧的窗口、且 `channel` 相符的消息。
 * 协议与校验在 `sandbox/runtime/messages.ts`（与沙箱运行时共用）。artifact 帧里是不透明源，`postMessage` 的目标源只能写 `*`；
 * 通道号不是秘密，防的是同页里别的帧冒充。设计画布的实时帧（portal）有真实的源：构造时给 `targetOrigin`，
 * 帧被带到别处（如 portal 握手落到主站登录页）时消息不会送达。
 */
import {
	fitsMessageLimit,
	type PageMessage,
	type PageMessageKind,
	type ParentMessageBody,
	PROTOCOL_VERSION,
	parsePageMessage,
} from "../../../sandbox/runtime/messages";

type PageOf<K extends PageMessageKind> = Extract<PageMessage, { kind: K }>;

/** 16 位小写十六进制。 */
export function newChannel(): string {
	const bytes = new Uint8Array(8);
	crypto.getRandomValues(bytes);
	return Array.from(bytes, (b) => b.toString(16).padStart(2, "0")).join("");
}

export class FrameLink {
	readonly channel = newChannel();
	private readonly frame: HTMLIFrameElement;
	private readonly targetOrigin: string;
	private readonly restoreSource: boolean;
	private readonly handlers = new Map<
		PageMessageKind,
		Set<(msg: PageMessage) => void>
	>();
	private readonly loadHandlers = new Set<() => void>();
	// 帧每次加载后要重发的选择状态：页面重载（新版本、帧重新申请、热更整页刷新）会丢掉它们。
	// 最近一次的选中按偏移（`select-source`）或设计画布的源码位置（`select-loc`）恢复
	private mode: Extract<ParentMessageBody, { kind: "select-mode" }> | null =
		null;
	private pins: Extract<ParentMessageBody, { kind: "select-pins" }> | null =
		null;
	private anchorPins: Extract<
		ParentMessageBody,
		{ kind: "anchor-pins" }
	> | null = null;
	private source: Extract<
		ParentMessageBody,
		{ kind: "select-source" } | { kind: "select-loc" }
	> | null = null;
	// 选择模式要等帧加载完才能重发。帧换了页面、还没进入选择模式的这一段，点按和键盘会落到页面自己的按钮上，
	// 所以给 iframe 加 `inert` 挡住，等页面处理过 `select-mode` 再放开
	private loaded = false;
	// 正在加载的页面要换掉一个看得见的旧页面
	private replacing = false;
	private guarded = false;
	private focused = false;
	// 转给页面、还没收到应答的点选：页面正好换掉时会丢，加载完补发
	private pending: { x: number; y: number } | null = null;
	private readonly onGuard?: (on: boolean) => void;
	private readonly srcObserver = new MutationObserver(() => {
		this.loaded = false;
		this.guard();
	});
	private readonly onMessage = (event: MessageEvent) => {
		const win = this.frame.contentWindow;
		if (!win || event.source !== win) return;
		const msg = parsePageMessage(event.data);
		// 选择与评论模式下点击由 `guard` 挡着、由 `pick` 转交，页面不用再挡
		if (msg?.kind === "arrived") {
			const on = this.replacing && !this.mode?.mode;
			// 答过才清，不看 `load`：两者从不同的路来，先后不定
			this.replacing = false;
			this.send({ kind: "replaced", on });
			return;
		}
		if (!msg || msg.channel !== this.channel) return;
		// 加载完之前的 `ready` 是 `pick` 提前打招呼引来的，可能还是旧页面的；加载完会再收到一次
		if (msg.kind === "ready" && !this.loaded) return;
		if (
			msg.kind === "select" &&
			msg.at?.x === this.pending?.x &&
			msg.at?.y === this.pending?.y
		)
			this.pending = null;
		// 用户在页面里点选的元素也算「最近一次的选中」，重载后照样重新选中它
		if (msg.kind === "select" && !msg.located) {
			const src = msg.selection?.src ?? null;
			const loc = msg.selection?.loc ?? null;
			this.source =
				src !== null
					? { kind: "select-source", src }
					: loc !== null
						? { kind: "select-loc", loc }
						: null;
		}
		// `guard` 发出的 `keep-scroll` 的回复：页面按顺序处理消息，收到它时选择模式已经生效
		if (msg.kind === "scroll" && this.loaded) this.unguard();
		for (const cb of [...(this.handlers.get(msg.kind) ?? [])]) cb(msg);
	};

	private readonly onLoad = () => {
		this.loaded = true;
		this.send({ kind: "hello" });
		if (this.mode) this.send(this.mode);
		if (this.pins) this.send(this.pins);
		if (this.anchorPins) this.send(this.anchorPins);
		if (this.source && this.restoreSource) this.send(this.source);
		if (this.guarded) this.send({ kind: "keep-scroll" });
		for (const cb of [...this.loadHandlers]) cb();
		// 点的时候还看着旧页面：滚动位置恢复之后同一处才是那个元素
		if (this.pending) this.send({ kind: "select-pick", ...this.pending });
	};

	/**
	 * `targetOrigin`：帧的源；缺省 `*`（不透明源的 artifact 帧）。
	 * `restoreSource: false`：加载后不重发选中。页面换了版本时原来的偏移可能指向别的元素，由调用方换算后自己恢复。
	 * `onGuard`：选择模式下帧开始 / 不再被挡住。
	 */
	constructor(
		frame: HTMLIFrameElement,
		targetOrigin = "*",
		{
			restoreSource = true,
			onGuard,
		}: { restoreSource?: boolean; onGuard?(on: boolean): void } = {},
	) {
		this.frame = frame;
		this.restoreSource = restoreSource;
		this.targetOrigin = targetOrigin;
		this.onGuard = onGuard;
		// 重设同一个地址也算一次重载，同样会通知
		this.srcObserver.observe(frame, { attributeFilter: ["src"] });
		window.addEventListener("message", this.onMessage);
		frame.addEventListener("load", this.onLoad);
	}

	/** 发给帧里的页面；帧还没有窗口或消息超限时丢弃。最近一次的 `select-mode`、`select-pins`、`anchor-pins`、选中（`select-source` / `select-loc`）在帧每次加载后重发。 */
	post(body: ParentMessageBody): void {
		const selecting = !!this.mode?.mode;
		this.send(body);
		if (body.kind === "design-reload") {
			this.loaded = false;
			this.guard();
		}
		if (body.kind !== "select-mode") return;
		if (body.mode === null) this.unguard();
		else if (!selecting) {
			this.guard();
			if (this.loaded) this.send({ kind: "keep-scroll" });
		}
	}

	/** 就要换掉眼前的页面：新页面据此在露出来之前不收点击。 */
	replace(): void {
		this.replacing = true;
	}

	/**
	 * 选择模式下点在帧上、帧却没收到的点击（帧被挡住，或新页面还没画出来）：按帧视口坐标转给页面选取。
	 * 换页面期间立即问当前的页面，旧页面还在时选中的就是眼前那个元素；没有应答的等加载完再选。
	 */
	pick(x: number, y: number): void {
		if (!this.mode?.mode) return;
		this.pending = { x, y };
		if (this.guarded) this.focused = true;
		if (!this.loaded) {
			this.send({ kind: "hello" });
			this.send(this.mode);
		}
		this.send({ kind: "select-pick", x, y });
	}

	private guard(): void {
		if (this.guarded || !this.mode?.mode) return;
		this.guarded = true;
		this.focused = document.activeElement === this.frame;
		this.frame.inert = true;
		this.onGuard?.(true);
	}

	private unguard(): void {
		if (!this.guarded) return;
		this.guarded = false;
		this.frame.inert = false;
		// `inert` 会让帧失去焦点；用户没把焦点移到别处时还给它
		if (this.focused && document.activeElement === document.body)
			this.frame.focus();
		this.onGuard?.(false);
	}

	private send(body: ParentMessageBody): void {
		switch (body.kind) {
			case "select-mode":
				this.mode = body;
				// 关掉模式时页面清掉选中，重载后也不再恢复
				if (body.mode === null) {
					this.source = null;
					this.pending = null;
				}
				break;
			case "select-pins":
				this.pins = body;
				break;
			case "anchor-pins":
				this.anchorPins = body;
				break;
			case "select-source":
				this.source = body.src === null ? null : body;
				break;
			case "select-loc":
				this.source = body;
				break;
		}
		const win = this.frame.contentWindow;
		if (!win) return;
		const msg = { v: PROTOCOL_VERSION, channel: this.channel, ...body };
		if (!fitsMessageLimit(msg)) return;
		win.postMessage(msg, this.targetOrigin);
	}

	/** 订阅页面发来的某种消息。返回取消订阅。 */
	on<K extends PageMessageKind>(
		kind: K,
		cb: (msg: PageOf<K>) => void,
	): () => void {
		let set = this.handlers.get(kind);
		if (!set) {
			set = new Set();
			this.handlers.set(kind, set);
		}
		const fn = cb as (msg: PageMessage) => void;
		set.add(fn);
		return () => {
			this.handlers.get(kind)?.delete(fn);
		};
	}

	/** 帧每次加载完成（`hello` 已发出之后）调用。返回取消订阅。 */
	onLoaded(cb: () => void): () => void {
		this.loadHandlers.add(cb);
		return () => {
			this.loadHandlers.delete(cb);
		};
	}

	dispose(): void {
		this.unguard();
		this.srcObserver.disconnect();
		window.removeEventListener("message", this.onMessage);
		this.frame.removeEventListener("load", this.onLoad);
		this.handlers.clear();
		this.loadHandlers.clear();
	}
}
