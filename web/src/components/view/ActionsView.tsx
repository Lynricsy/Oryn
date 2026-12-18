/**
 * 视图的 `actions` 块，按钮分三种：
 * - 发送型：点一个即作答（正文是该按钮的 prompt），之后整组发送型按钮锁定并标出选中的那个；
 * - 填入型（compose）：把 prompt 填进输入框，由主人改完再发，不作答、不锁定；
 * - 链接：在新窗口打开地址，不受锁定影响。
 * 外观：主操作是墨色，其余是瓷白底 + 细边（`secondary`）；在卡底里整组靠右。
 */
import { type ReactNode, useState } from "react";
import { useTranslation } from "react-i18next";
import type { ActionsBlock } from "../../lib/view/spec";
import { Icon } from "../ui/icons";
import { Button, buttonClass, describeError, Spinner } from "../ui/primitives";
import { useView } from "./context";

export function ActionsView({ block }: { block: ActionsBlock }): ReactNode {
	const { t } = useTranslation();
	const view = useView();
	const [local, setLocal] = useState<{
		choice: number;
		status: "pending" | "done";
	} | null>(null);
	const [failure, setFailure] = useState<unknown>(null);

	const answer = view.answers.get(block.path);
	const chosen = answer?.kind === "action" ? answer.choice : local?.choice;
	const locked = chosen !== undefined;
	const canAnswer = !locked && view.interactive && !!view.onAnswer;
	const pending = local?.status === "pending" && answer === undefined;

	const choose = async (choice: number) => {
		const button = block.buttons[choice];
		if (
			!canAnswer ||
			!view.onAnswer ||
			button?.kind !== "prompt" ||
			button.compose
		)
			return;
		setFailure(null);
		setLocal({ choice, status: "pending" });
		try {
			await view.onAnswer(
				{ block: block.path, kind: "action", choice },
				button.prompt,
			);
			setLocal({ choice, status: "done" });
		} catch (err) {
			setLocal(null);
			setFailure(err);
		}
	};

	return (
		<div className="flex min-w-0 flex-col gap-1.5 [.view-foot_&]:items-end">
			<div className="flex flex-wrap gap-1.5 [.view-foot_&]:justify-end">
				{block.buttons.map((b, i) => {
					const tone = b.variant === "primary" ? "primary" : "secondary";
					if (b.kind === "link") {
						// 参数还在流式时地址可能残缺：先显示同样外观的禁用按钮
						if (view.streaming)
							return (
								<Button
									// biome-ignore lint/suspicious/noArrayIndexKey: 按钮的下标就是作答里的 choice
									key={i}
									size="sm"
									variant={tone}
									disabled
									className="max-w-full"
								>
									<span className="min-w-0 truncate">{b.label}</span>
									<Icon
										name="arrowUpRight"
										size={12}
										className="shrink-0"
										aria-hidden
									/>
								</Button>
							);
						return (
							<a
								// biome-ignore lint/suspicious/noArrayIndexKey: 按钮的下标就是作答里的 choice
								key={i}
								href={b.url}
								target="_blank"
								rel="noreferrer noopener"
								title={b.label}
								className={`${buttonClass(tone, "sm")} max-w-full no-underline`}
							>
								<span className="min-w-0 truncate">{b.label}</span>
								<Icon
									name="arrowUpRight"
									size={12}
									className="shrink-0"
									aria-hidden
								/>
								<span className="sr-only">{t("view.block.opens")}</span>
							</a>
						);
					}
					if (b.compose)
						return (
							<Button
								// biome-ignore lint/suspicious/noArrayIndexKey: 按钮的下标就是作答里的 choice
								key={i}
								size="sm"
								variant={tone}
								icon="edit"
								title={b.label}
								// 只填进输入框、不作答，所以不随组锁定
								disabled={!view.interactive || !view.onCompose}
								onClick={() => view.onCompose?.(b.prompt)}
								className="max-w-full"
							>
								<span className="min-w-0 truncate">{b.label}</span>
							</Button>
						);
					const isChosen = locked && i === chosen;
					return (
						<Button
							// biome-ignore lint/suspicious/noArrayIndexKey: 按钮的下标就是作答里的 choice
							key={i}
							size="sm"
							variant={isChosen ? "primary" : locked ? "secondary" : tone}
							icon={isChosen && !pending ? "check" : undefined}
							title={b.label}
							// 选中的那个保持墨色（不走禁用态的灰底），只是不再响应
							disabled={locked ? !isChosen : !canAnswer}
							aria-disabled={isChosen || undefined}
							aria-pressed={locked ? isChosen : undefined}
							onClick={isChosen ? undefined : () => choose(i)}
							className="max-w-full"
						>
							{isChosen && pending && <Spinner size={12} />}
							<span className="min-w-0 truncate">{b.label}</span>
						</Button>
					);
				})}
			</div>
			{failure !== null && !locked && (
				<span role="alert" className="text-err text-xs">
					{t("view.form.failed", { error: describeError(failure, t) })}
				</span>
			)}
			{locked && !pending && (
				<span className="sr-only" role="status">
					{t("view.form.chosen", { label: block.buttons[chosen]?.label ?? "" })}
				</span>
			)}
		</div>
	);
}
