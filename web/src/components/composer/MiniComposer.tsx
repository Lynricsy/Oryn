/**
 * 对话框与浮卡里的小输入框（旁路提问的提问与追问、解释卡的追问）：随内容长高、能换行，右边是发送钮。
 * 发送键跟随「设置 → 输入」；输入法选词的回车不发送。
 */
import { type ReactNode, useRef } from "react";
import { isSendKey } from "../../lib/composer";
import { useImeComposition } from "../../lib/ime";
import { FIELD } from "../ui/primitives";
import { SendKey, useSendTitle } from "./ComposerParts";
import { useGrowingInput } from "./useGrowingInput";

export function MiniComposer({
	value,
	onChange,
	onSend,
	placeholder,
	sendLabel,
	disabled = false,
	waiting = false,
	autoFocus,
	kept,
}: {
	value: string;
	onChange: (next: string) => void;
	/** 只在有文字、没禁用时调用 */
	onSend: () => void;
	placeholder: string;
	sendLabel: string;
	disabled?: boolean;
	/** 已发出、还没应答 */
	waiting?: boolean;
	autoFocus?: boolean;
	/** 内容由调用方保留：离开页面不用先确认 */
	kept?: boolean;
}): ReactNode {
	const ref = useRef<HTMLTextAreaElement>(null);
	const ime = useImeComposition();
	useGrowingInput(ref, value, false);
	const title = useSendTitle(sendLabel);
	const canSend = !disabled && !waiting && value.trim() !== "";
	return (
		<div className="relative min-w-0 flex-1">
			<textarea
				ref={ref}
				rows={1}
				// biome-ignore lint/a11y/noAutofocus: 打开就是为了输入
				autoFocus={autoFocus}
				aria-label={placeholder}
				placeholder={placeholder}
				data-draft-kept={kept ? "" : undefined}
				value={value}
				disabled={disabled}
				className={`${FIELD} block max-h-[40vh] resize-none py-2.5 pr-11 leading-5`}
				onChange={(e) => onChange(e.target.value)}
				onKeyDown={(e) => {
					if (ime.shouldIgnoreKeyDown(e) || !isSendKey(e.nativeEvent)) return;
					e.preventDefault();
					if (canSend) onSend();
				}}
				onCompositionStart={ime.onCompositionStart}
				onCompositionEnd={ime.onCompositionEnd}
				onBlur={ime.onBlur}
			/>
			<div className="absolute right-1 bottom-1 flex">
				<SendKey
					label={sendLabel}
					title={title}
					disabled={!canSend}
					waiting={waiting}
					onClick={onSend}
				/>
			</div>
		</div>
	);
}
