/** 展开箭头：全部步骤、折起来那一块、卡里的小开关都用它。点开时转向下，合上转回来（方向看最近的 aria-expanded）。 */
import type { ReactNode } from "react";

export const Chev = (): ReactNode => (
	<span className="tl-chev" aria-hidden="true">
		<svg
			viewBox="0 0 16 16"
			fill="none"
			stroke="currentColor"
			strokeWidth="1.8"
			strokeLinecap="round"
			strokeLinejoin="round"
			aria-hidden="true"
		>
			<path d="m6 3.5 4.5 4.5L6 12.5" />
		</svg>
	</span>
);
