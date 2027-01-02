/** 随内容长高的多行框：靠 `field-sizing`，不认它的 Safari（26.2 之前）按内容量高。 */
import { type ComponentProps, type ReactNode, useRef } from "react";
import { useGrowingInput } from "../composer/useGrowingInput";
import { TextArea } from "./primitives";

const CSS_GROWS =
	globalThis.CSS?.supports?.("field-sizing", "content") ?? false;

export function GrowingTextArea({
	value,
	className = "",
	...rest
}: Omit<ComponentProps<typeof TextArea>, "value" | "ref"> & {
	value: string;
}): ReactNode {
	const ref = useRef<HTMLTextAreaElement>(null);
	useGrowingInput(ref, value, CSS_GROWS);
	return (
		<TextArea
			rows={1}
			{...rest}
			ref={ref}
			value={value}
			className={`field-sizing-content resize-none ${className}`}
		/>
	);
}
