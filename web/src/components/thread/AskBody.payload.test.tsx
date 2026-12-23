/**
 * ask / askDialog 的提交载荷：内联快照由改成分步填写之前的平铺界面（`750b5ef1`）生成，分步界面填同样的内容必须逐字段一致。
 */
import { cleanup, fireEvent, render, screen } from "@testing-library/react";
import { beforeEach, expect, it, vi } from "vitest";
import type { AskQuestion } from "../../omp/types";
import { clearAskDrafts } from "../../state/ask-drafts";
import { sendAskAnswer } from "../../state/ask-send";
import { UiRequestCard } from "./UiRequestCard";

vi.mock("../../state/ask-send", async (importOriginal) => ({
	...(await importOriginal<Record<string, unknown>>()),
	sendAskAnswer: vi.fn(),
}));

const SINGLE: AskQuestion = {
	id: "db",
	header: "存储",
	question: "用哪个数据库？",
	options: [
		{ label: "SQLite", description: "单文件", preview: "file.db" },
		{ label: "Postgres" },
	],
	recommended: 0,
};
const MULTI: AskQuestion = {
	id: "targets",
	question: "发布到哪些平台？",
	options: [{ label: "Linux" }, { label: "macOS" }, { label: "Windows" }],
	multi: true,
};
const TEXT: AskQuestion = {
	id: "name",
	question: "叫什么名字？",
	options: [{ label: "随便" }],
};
const BOTH: AskQuestion = {
	id: "extra",
	question: "还要什么？",
	options: [{ label: "测试" }, { label: "文档" }],
	multi: true,
};

beforeEach(() => {
	vi.mocked(sendAskAnswer).mockClear();
	// 各用例的请求 id 相同，真实的不会重复
	clearAskDrafts();
});

const pick = (label: string) =>
	fireEvent.click(screen.getByLabelText(new RegExp(`^${label}`)));
/** 第 `i` 题的自定义回答；平铺时各题同屏，分步时只有当前题 */
const type = (i: number, value: string) => {
	const fields = screen.getAllByPlaceholderText("其他回答…");
	const field = fields[fields.length > 1 ? i : 0];
	if (field) fireEvent.change(field, { target: { value } });
};
const next = () => {
	const b = screen.queryByRole("button", { name: /下一步|检查回答/ });
	if (b) fireEvent.click(b);
};

function submitted(method: "ask" | "askDialog", questions: AskQuestion[]) {
	render(
		<UiRequestCard
			threadId={`T-${method}`}
			queued={0}
			req={{ type: "extension_ui_request", id: "r1", method, questions }}
		/>,
	);
	const many = questions.length > 1;
	for (const [i, q] of questions.entries()) {
		if (q === SINGLE) {
			// 改选：只留最后一次
			pick("SQLite");
			pick("Postgres");
		} else if (q === MULTI) {
			// 多选按点选先后回传，取消的不带
			pick("Windows");
			pick("macOS");
			pick("Linux");
			pick("macOS");
		} else if (q === TEXT) type(i, "  猫头鹰 \n");
		else {
			pick("文档");
			type(i, " 示例 ");
		}
		if (many) next();
	}
	fireEvent.click(screen.getByRole("button", { name: "提交" }));
	expect(sendAskAnswer).toHaveBeenCalledTimes(1);
	return vi.mocked(sendAskAnswer).mock.calls[0]?.[1];
}

it("ask 多问题：单选、多选、自定义文本、选项加自定义文本", () => {
	expect(submitted("ask", [SINGLE, MULTI, TEXT, BOTH])).toMatchInlineSnapshot(`
		{
		  "answers": [
		    {
		      "id": "db",
		      "selectedOptions": [
		        "Postgres",
		      ],
		    },
		    {
		      "id": "targets",
		      "selectedOptions": [
		        "Windows",
		        "Linux",
		      ],
		    },
		    {
		      "customInput": "猫头鹰",
		      "id": "name",
		      "selectedOptions": [],
		    },
		    {
		      "customInput": "示例",
		      "id": "extra",
		      "selectedOptions": [
		        "文档",
		      ],
		    },
		  ],
		  "id": "r1",
		  "type": "extension_ui_response",
		}
	`);
});

it("askDialog 多问题：同样的回答，结果带题目与选项原文", () => {
	expect(
		submitted("askDialog", [SINGLE, MULTI, TEXT, BOTH]),
	).toMatchInlineSnapshot(`
		{
		  "askDialog": {
		    "kind": "submit",
		    "results": [
		      {
		        "id": "db",
		        "multi": false,
		        "options": [
		          "SQLite",
		          "Postgres",
		        ],
		        "question": "用哪个数据库？",
		        "selectedOptions": [
		          "Postgres",
		        ],
		      },
		      {
		        "id": "targets",
		        "multi": true,
		        "options": [
		          "Linux",
		          "macOS",
		          "Windows",
		        ],
		        "question": "发布到哪些平台？",
		        "selectedOptions": [
		          "Windows",
		          "Linux",
		        ],
		      },
		      {
		        "customInput": "猫头鹰",
		        "id": "name",
		        "multi": false,
		        "options": [
		          "随便",
		        ],
		        "question": "叫什么名字？",
		        "selectedOptions": [],
		      },
		      {
		        "customInput": "示例",
		        "id": "extra",
		        "multi": true,
		        "options": [
		          "测试",
		          "文档",
		        ],
		        "question": "还要什么？",
		        "selectedOptions": [
		          "文档",
		        ],
		      },
		    ],
		  },
		  "id": "r1",
		  "type": "extension_ui_response",
		}
	`);
});

it("只有一个问题的 ask", () => {
	expect(submitted("ask", [BOTH])).toMatchInlineSnapshot(`
		{
		  "answers": [
		    {
		      "customInput": "示例",
		      "id": "extra",
		      "selectedOptions": [
		        "文档",
		      ],
		    },
		  ],
		  "id": "r1",
		  "type": "extension_ui_response",
		}
	`);
});

it("只有一个问题的 askDialog", () => {
	expect(submitted("askDialog", [SINGLE])).toMatchInlineSnapshot(`
		{
		  "askDialog": {
		    "kind": "submit",
		    "results": [
		      {
		        "id": "db",
		        "multi": false,
		        "options": [
		          "SQLite",
		          "Postgres",
		        ],
		        "question": "用哪个数据库？",
		        "selectedOptions": [
		          "Postgres",
		        ],
		      },
		    ],
		  },
		  "id": "r1",
		  "type": "extension_ui_response",
		}
	`);
});

it.each(["ask", "askDialog"] as const)(
	"%s：题目 id 与对象原型上的名字相同也照常作答",
	(method) => {
		const odd: AskQuestion[] = ["constructor", "__proto__", "toString"].map(
			(id, i) => ({
				id,
				question: `第 ${i} 题`,
				options: [{ label: `选项${i}` }],
			}),
		);
		const [single] = odd;
		render(
			<UiRequestCard
				threadId="T-odd"
				queued={0}
				req={{
					type: "extension_ui_request",
					id: `odd-${method}`,
					method,
					questions: [single as AskQuestion],
				}}
			/>,
		);
		expect(screen.getByRole("button", { name: "提交" })).toBeDisabled();
		pick("选项0");
		fireEvent.click(screen.getByRole("button", { name: "提交" }));
		expect(
			JSON.stringify(vi.mocked(sendAskAnswer).mock.calls[0]?.[1]),
		).toContain('"id":"constructor"');
		cleanup();

		render(
			<UiRequestCard
				threadId="T-odd"
				queued={0}
				req={{
					type: "extension_ui_request",
					id: `odd-many-${method}`,
					method,
					questions: odd,
				}}
			/>,
		);
		// 都没答：走到汇总页，不能提交
		for (let i = 0; i < odd.length; i++) next();
		expect(screen.getByRole("button", { name: "提交" })).toBeDisabled();
	},
);
