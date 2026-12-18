/** Markdown 部件用到的图标：与应用图标表（`ui/icons.tsx`）同一组 Phosphor 字形，单独列出供沙箱查看器打包。 */
import type { Icon as PhosphorIcon } from "@phosphor-icons/react";
import { CaretDown } from "@phosphor-icons/react/dist/csr/CaretDown";
import { CaretRight } from "@phosphor-icons/react/dist/csr/CaretRight";
import { CaretUp } from "@phosphor-icons/react/dist/csr/CaretUp";
import { Info } from "@phosphor-icons/react/dist/csr/Info";
import { Lightbulb } from "@phosphor-icons/react/dist/csr/Lightbulb";
import { Megaphone } from "@phosphor-icons/react/dist/csr/Megaphone";
import { Sparkle } from "@phosphor-icons/react/dist/csr/Sparkle";
import { WarningCircle } from "@phosphor-icons/react/dist/csr/WarningCircle";
import { WarningOctagon } from "@phosphor-icons/react/dist/csr/WarningOctagon";
import type { ReactNode } from "react";

const GLYPHS = {
	info: Info,
	lightbulb: Lightbulb,
	megaphone: Megaphone,
	alert: WarningCircle,
	octagonAlert: WarningOctagon,
	sparkle: Sparkle,
	chevronRight: CaretRight,
	chevronUp: CaretUp,
	chevronDown: CaretDown,
} satisfies Record<string, PhosphorIcon>;

export type GlyphName = keyof typeof GLYPHS;

/** 装饰图标（读屏跳过）。 */
export function Glyph({
	name,
	size,
	className,
}: {
	name: GlyphName;
	size: number;
	className?: string;
}): ReactNode {
	const G = GLYPHS[name];
	return <G size={size} className={className} aria-hidden focusable="false" />;
}
