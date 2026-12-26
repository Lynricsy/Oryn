/**
 * 把项目待办交给 agent 的两条路：
 * - `prefill`：把待办原文与项目、待办 id 交给首屏后跳过去，主人可改模型、执行环境、附件再发（发送时服务端把待办挂到新线程）。
 * - `startThread`：用项目默认配置（新 orb、默认模型与浏览器 Profile）立即开线程，提示词就是待办原文；建好后轻提示给出「打开线程」。
 *   默认 Profile 被占用等失败时弹错误提示，主人可改走 `prefill`（首屏有冲突对话框）。
 */
import { useQueryClient } from "@tanstack/react-query";
import { useState } from "react";
import { useTranslation } from "react-i18next";
import { useNavigate } from "react-router";
import {
	type ProjectTodo,
	projectTodoKeys,
} from "../../api/project-todos-queries";
import { inert } from "../../lib/ask-secret";
import { createThread } from "../../state/actions";
import { showToast } from "../../state/toasts";
import { uiStore } from "../../state/ui";
import { addPendingPrompt } from "../transcript/pending-prompt";
import { describeError } from "../ui/primitives";

/**
 * 待办作为主人的消息发出时的文字。不是主人登记的、协调者改过文字的、助手最后动过的，其中的密钥引用不算主人授权
 * （主人后来改过也一样：分不清哪几个字是谁写的）。线程里的 agent 改不了别人登记的，只能勾选。
 */
export function todoPrompt(todo: ProjectTodo): string {
	const own =
		todo.origin === "owner" &&
		todo.spaceEditedAt === undefined &&
		todo.lastEdit?.by !== "assistant";
	return own ? todo.text : inert(todo.text);
}

export function useTodoDispatch(projectId: string): {
	prefill(todo: ProjectTodo): void;
	startThread(todo: ProjectTodo): Promise<void>;
	/** 正在为其开线程的待办 id：该行的两个派发入口禁用，防连点 */
	starting: string | null;
} {
	const { t } = useTranslation();
	const qc = useQueryClient();
	const navigate = useNavigate();
	const [starting, setStarting] = useState<string | null>(null);
	return {
		prefill: (todo) => {
			uiStore
				.getState()
				.seedHome({ text: todoPrompt(todo), projectId, todoId: todo.id });
			navigate("/");
		},
		startThread: async (todo) => {
			if (starting) return;
			setStarting(todo.id);
			try {
				const thread = await createThread({
					projectId,
					prompt: todoPrompt(todo),
					executor: { kind: "new_orb" },
					todoId: todo.id,
				});
				addPendingPrompt(thread.id, todoPrompt(todo));
				void qc.invalidateQueries({
					queryKey: projectTodoKeys.list(projectId),
				});
				showToast({
					text: t("projectTodos.started"),
					action: {
						label: t("projectTodos.openThread"),
						run: () => navigate(`/t/${thread.id}`),
						leaves: true,
					},
				});
			} catch (e) {
				showToast({ text: describeError(e, t), tone: "err" });
			} finally {
				setStarting(null);
			}
		},
		starting,
	};
}
