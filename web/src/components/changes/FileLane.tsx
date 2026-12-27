/**
 * 连续审阅里一个文件的代码：自己左右滑，不带动别的文件；上下滚动交给外面的整页。
 * 只装着视口附近的行，高度占满整个文件，行按整页里的位置摆。
 */
import {
	type CSSProperties,
	type ReactNode,
	useLayoutEffect,
	useRef,
} from "react";

export function FileLane({
	name,
	top,
	height,
	/** 最长一行要的宽度；并排时自动折行，不给 */
	content,
	/** 各文件滑到哪了：滚远了会卸载，回来时还原 */
	offsets,
	children,
}: {
	name: string;
	top: number;
	height: number;
	content?: string;
	offsets: Map<string, number>;
	children: ReactNode;
}): ReactNode {
	const laneRef = useRef<HTMLDivElement>(null);
	const barRef = useRef<HTMLDivElement>(null);
	// biome-ignore lint/correctness/useExhaustiveDependencies: 只在挂载时还原
	useLayoutEffect(() => {
		const at = offsets.get(name);
		if (!at) return;
		if (laneRef.current) laneRef.current.scrollLeft = at;
		if (barRef.current) barRef.current.scrollLeft = at;
	}, []);
	const wide: CSSProperties = {
		minWidth: content ? `max(100%, ${content})` : "100%",
	};
	return (
		<div className="group/lane absolute inset-x-0" style={{ top, height }}>
			<div
				ref={laneRef}
				data-stack-lane={name}
				className="h-full overflow-x-auto overflow-y-hidden overscroll-x-contain [scrollbar-width:none] [&::-webkit-scrollbar]:hidden"
				onScroll={(e) => {
					const x = e.currentTarget.scrollLeft;
					offsets.set(name, x);
					if (barRef.current && barRef.current.scrollLeft !== x)
						barRef.current.scrollLeft = x;
				}}
			>
				<div className="relative h-full" style={wide}>
					{children}
				</div>
			</div>
			{content && (
				// 鼠标用的滚动条：文件很长时也贴在可见范围的底边；移上来才显示，不压着代码
				<div
					ref={barRef}
					aria-hidden
					data-stack-bar=""
					tabIndex={-1}
					className="sticky bottom-0 z-[2] -mt-2.5 h-2.5 overflow-x-auto overflow-y-hidden opacity-0 transition-opacity duration-150 active:opacity-100 group-hover/lane:opacity-100 pointer-coarse:hidden"
					onScroll={(e) => {
						const x = e.currentTarget.scrollLeft;
						if (laneRef.current && laneRef.current.scrollLeft !== x)
							laneRef.current.scrollLeft = x;
					}}
				>
					<div className="h-px" style={wide} />
				</div>
			)}
		</div>
	);
}
