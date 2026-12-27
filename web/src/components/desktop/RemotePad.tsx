/**
 * 手机上放大后的远程画面：远端分辨率不变，本地放大 1 到 {@link MAX_ZOOM} 倍，手指当触控板用（手势见 touchpad.ts）。
 * - 横屏时整块桌面放得下；竖屏时先铺满高度，左右的部分跟着指针走，捏合能缩到看见整块。
 * - 你在操作：画面跟着指针走，指针总在中间一半以内。只在看：手指拖着画面看别处。
 * - 键盘弹出来时画面不缩小，只是露出来的少了。
 * - 平板上接了鼠标：点哪里就是哪里，不当触控板。
 * 位置直接写进样式，不经 React：手指滑动时每一帧都在变。
 */
import {
	type PointerEvent,
	type ReactNode,
	type Ref,
	useEffect,
	useImperativeHandle,
	useLayoutEffect,
	useRef,
	useState,
} from "react";
import { type PadHost, RIGHT, TouchPad } from "./touchpad";

const MAX_ZOOM = 3;
/** 手指滑 1 像素，指针走 1.25 像素：不抬手也能从一边走到另一边 */
const SPEED = 1.25;

const clamp = (v: number, lo: number, hi: number): number =>
	Math.min(hi, Math.max(lo, v));

/** 一个方向上画面的位置：放得下就居中，放不下就两边不露空。 */
const settle = (size: number, view: number, at: number): number =>
	size <= view ? (view - size) / 2 : clamp(at, view - size, 0);

/** 指针出了中间一半，画面才跟过去。 */
const follow = (view: number, at: number, pointer: number): number => {
	const x = at + pointer;
	if (x < view * 0.25) return at + view * 0.25 - x;
	if (x > view * 0.75) return at + view * 0.75 - x;
	return at;
};

export interface RemotePadHandle {
	/** 在看见整块（或铺满）和 2 倍之间切换 */
	toggleZoom(): void;
	/** 松开按着的键：交还之前调用，这时还发得出去 */
	letGo(): void;
}

export function RemotePad({
	remote,
	live,
	landscape,
	typing,
	send,
	onZoom,
	handle,
	children,
}: {
	/** 远端分辨率；还没连上时为 null */
	remote: { w: number; h: number } | null;
	/** 你在操作；为假时只看 */
	live: boolean;
	landscape: boolean;
	/** 系统键盘开着 */
	typing: boolean;
	/** 发指针状态：远端像素坐标与按键位 */
	send: (x: number, y: number, mask: number) => void;
	/** 倍数变了（按 0.1 取整） */
	onZoom: (zoom: number) => void;
	handle: Ref<RemotePadHandle>;
	/** 放 noVNC 画布的容器，铺满这里 */
	children: ReactNode;
}): ReactNode {
	const boxRef = useRef<HTMLDivElement>(null);
	const innerRef = useRef<HTMLDivElement>(null);
	const pointerRef = useRef<HTMLSpanElement>(null);
	const [ring, setRing] = useState<{ n: number; button: number } | null>(null);
	const w = remote?.w ?? 1280;
	const h = remote?.h ?? 800;

	// 当前视图。at = 画面左上角在盒子里的位置，p = 指针在桌面上的比例位置
	const view = useRef({
		bw: 0,
		bh: 0,
		base: 0,
		zoom: 1,
		from: 1,
		at: { x: 0, y: 0 },
		p: { x: 0.5, y: 0.5 },
		mask: 0,
	}).current;
	const props = useRef({ w, h, live, landscape, typing, send, onZoom });
	props.current = { w, h, live, landscape, typing, send, onZoom };

	const api = useRef(
		(() => {
			const size = () => ({
				W: props.current.w * view.base * view.zoom,
				H: props.current.h * view.base * view.zoom,
			});
			const minZoom = () =>
				Math.min(
					1,
					Math.min(view.bw / props.current.w, view.bh / props.current.h) /
						view.base,
				);
			const paint = () => {
				const inner = innerRef.current;
				if (!inner || !view.base) return;
				const { W, H } = size();
				view.at = {
					x: settle(W, view.bw, view.at.x),
					y: settle(H, view.bh, view.at.y),
				};
				inner.style.width = `${W}px`;
				inner.style.height = `${H}px`;
				inner.style.transform = `translate(${view.at.x}px,${view.at.y}px)`;
				const dot = pointerRef.current;
				if (dot) {
					dot.style.left = `${view.p.x * 100}%`;
					dot.style.top = `${view.p.y * 100}%`;
				}
			};
			const track = () => {
				if (!props.current.live) return;
				const { W, H } = size();
				view.at = {
					x: follow(view.bw, view.at.x, view.p.x * W),
					y: follow(view.bh, view.at.y, view.p.y * H),
				};
			};
			/** 指针（或只看时的画面中心）留在原处，倍数变 */
			const zoomTo = (zoom: number) => {
				const old = size();
				const pin = props.current.live
					? {
							x: view.at.x + view.p.x * old.W,
							y: view.at.y + view.p.y * old.H,
						}
					: { x: view.bw / 2, y: view.bh / 2 };
				const spot = {
					x: (pin.x - view.at.x) / old.W,
					y: (pin.y - view.at.y) / old.H,
				};
				const last = Math.round(view.zoom * 10);
				view.zoom = clamp(zoom, minZoom(), MAX_ZOOM);
				const now = size();
				view.at = { x: pin.x - spot.x * now.W, y: pin.y - spot.y * now.H };
				track();
				paint();
				if (Math.round(view.zoom * 10) !== last)
					props.current.onZoom(Math.round(view.zoom * 10) / 10);
			};
			const emit = (mask: number) => {
				view.mask = mask;
				props.current.send(
					Math.round(view.p.x * (props.current.w - 1)),
					Math.round(view.p.y * (props.current.h - 1)),
					mask,
				);
			};
			return { size, paint, track, zoomTo, emit };
		})(),
	).current;

	const host: PadHost = {
		move(dx, dy) {
			if (!props.current.live) {
				view.at = { x: view.at.x + dx, y: view.at.y + dy };
				api.paint();
				return;
			}
			const { W, H } = api.size();
			view.p = {
				x: clamp(view.p.x + (dx * SPEED) / W, 0, 1),
				y: clamp(view.p.y + (dy * SPEED) / H, 0, 1),
			};
			api.track();
			api.paint();
			api.emit(view.mask);
		},
		buttons(mask) {
			if (mask) setRing((r) => ({ n: (r?.n ?? 0) + 1, button: mask }));
			api.emit(mask);
		},
		scroll(x, y) {
			const step = (n: number, more: number, less: number) => {
				for (let i = Math.abs(n); i > 0; i--) {
					api.emit(n > 0 ? more : less);
					api.emit(0);
				}
			};
			step(y, 16, 8);
			step(x, 64, 32);
		},
		zoom(factor, done) {
			api.zoomTo(view.from * factor);
			if (done) view.from = view.zoom;
		},
		held() {
			navigator.vibrate?.(10);
		},
	};
	const padRef = useRef<TouchPad | null>(null);
	padRef.current ??= new TouchPad(host);
	const pad = padRef.current;

	useImperativeHandle(
		handle,
		() => ({
			toggleZoom() {
				const zoom = view.zoom > 1.05 ? 1 : 2;
				innerRef.current?.toggleAttribute("data-ease", true);
				api.zoomTo(zoom);
				view.from = view.zoom;
			},
			letGo: () => pad.cancel(),
		}),
		[api, pad, view],
	);

	// 盒子、远端分辨率或方向变了：重算底倍数。键盘弹出只让盒子变矮，不重算
	useLayoutEffect(() => {
		const box = boxRef.current;
		if (!box) return;
		let fresh = true;
		const measure = () => {
			view.bw = box.clientWidth;
			view.bh = box.clientHeight;
			if (!view.bw || !view.bh) return;
			if (!view.base || !props.current.typing) {
				const fit = Math.min(view.bw / w, view.bh / h);
				view.base = landscape ? fit : Math.max(fit, view.bh / h);
			}
			if (fresh) {
				// 从中间看起
				const { W, H } = api.size();
				view.at = { x: (view.bw - W) / 2, y: (view.bh - H) / 2 };
				fresh = false;
			}
			api.track();
			api.paint();
		};
		view.base = 0;
		view.zoom = 1;
		view.from = 1;
		props.current.onZoom(1);
		measure();
		if (typeof ResizeObserver === "undefined") return;
		const ro = new ResizeObserver(measure);
		ro.observe(box);
		return () => ro.disconnect();
	}, [w, h, landscape, api, view]);

	// 接管时指针从看得见的正中间开始；不再操作、切到后台时松开按着的键
	useEffect(() => {
		if (!live) return;
		const { W, H } = api.size();
		if (W && H)
			view.p = {
				x: clamp((view.bw / 2 - view.at.x) / W, 0, 1),
				y: clamp((view.bh / 2 - view.at.y) / H, 0, 1),
			};
		api.paint();
		// 远端自己的指针还停在原处：移过来，不然画面上有两个
		api.emit(0);
		const hidden = () => {
			if (document.hidden) pad.cancel();
		};
		document.addEventListener("visibilitychange", hidden);
		return () => {
			document.removeEventListener("visibilitychange", hidden);
			pad.cancel();
		};
	}, [live, api, pad, view]);

	/** 鼠标：指针就在鼠标那里 */
	const mouse = (e: PointerEvent, mask: number) => {
		if (!live) return;
		const box = boxRef.current?.getBoundingClientRect();
		const { W, H } = api.size();
		if (!box || !W) return;
		view.p = {
			x: clamp((e.clientX - box.left - view.at.x) / W, 0, 1),
			y: clamp((e.clientY - box.top - view.at.y) / H, 0, 1),
		};
		api.paint();
		api.emit(mask);
	};
	/** DOM 的 buttons（1 左 2 右 4 中）→ RFB（1 左 2 中 4 右） */
	const mouseMask = (e: PointerEvent) =>
		(e.buttons & 1) | ((e.buttons & 4) >> 1) | ((e.buttons & 2) << 1);

	useEffect(() => {
		const box = boxRef.current;
		if (!box) return;
		// React 的 wheel 监听是被动的，拦不住页面缩放
		const onWheel = (e: WheelEvent) => {
			e.preventDefault();
			if (e.ctrlKey || e.metaKey) {
				api.zoomTo(view.zoom * Math.exp(-e.deltaY / 200));
				view.from = view.zoom;
			} else if (props.current.live) {
				api.emit(e.deltaY > 0 ? 16 : 8);
				api.emit(0);
			}
		};
		box.addEventListener("wheel", onWheel, { passive: false });
		return () => box.removeEventListener("wheel", onWheel);
	}, [api, view]);

	return (
		// biome-ignore lint/a11y/noStaticElementInteractions: 外面的舞台是 role="application"，这里只接手指和鼠标
		<div
			ref={boxRef}
			data-testid="desktop-pad"
			data-live={live ? "" : undefined}
			className="absolute inset-0 touch-none select-none overflow-hidden"
			onContextMenu={(e) => e.preventDefault()}
			// 手指落在画面上不抢焦点：键盘开着时它的输入框还在用
			onMouseDown={(e) => e.preventDefault()}
			onPointerDown={(e) => {
				innerRef.current?.toggleAttribute("data-ease", false);
				e.currentTarget.setPointerCapture?.(e.pointerId);
				if (e.pointerType === "mouse") mouse(e, mouseMask(e));
				else pad.down(e.pointerId, e.clientX, e.clientY, live);
			}}
			onPointerMove={(e) => {
				if (e.pointerType === "mouse") mouse(e, mouseMask(e));
				else pad.move(e.pointerId, e.clientX, e.clientY);
			}}
			onPointerUp={(e) => {
				if (e.pointerType === "mouse") mouse(e, mouseMask(e));
				else pad.up(e.pointerId);
			}}
			onPointerCancel={() => pad.cancel()}
		>
			<div ref={innerRef} className="remote-view">
				{/* 画布只用来看：手势都由外面这一层接 */}
				<div className="pointer-events-none absolute inset-0">{children}</div>
				{live && (
					<span ref={pointerRef} className="remote-pointer" aria-hidden>
						<svg width="20" height="24" viewBox="0 0 20 24" aria-hidden>
							<path
								d="M2 1v18l4.6-4.2L10 22l3-1.3-3.3-7L16 13z"
								fill="#111"
								stroke="#fff"
								strokeWidth="1.6"
								strokeLinejoin="round"
							/>
						</svg>
						{ring && (
							<i
								key={ring.n}
								data-button={ring.button === RIGHT ? "right" : undefined}
							/>
						)}
					</span>
				)}
			</div>
		</div>
	);
}
