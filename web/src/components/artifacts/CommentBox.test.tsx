import { fireEvent, render, screen } from "@testing-library/react";
import { expect, it, vi } from "vitest";
import { queryWrapper } from "../../test/query";
import { CommentBox } from "./CommentBox";

it("输入法组字中的 Esc 与 ⌘/Ctrl+Enter 归输入法：不关评论框、不提交；组字外照常", () => {
	const fetch = vi.fn(() => new Promise<Response>(() => {}));
	vi.stubGlobal("fetch", fetch);
	const onCancel = vi.fn();
	render(
		<CommentBox
			artifactId="A-1"
			anchor={{
				version: 1,
				path: "index.html",
				page: null,
				offset: null,
				tag: null,
				text: "",
				missing: false,
			}}
			at={{ x: 10, y: 10 }}
			bounds={{ width: 800, height: 600 }}
			onDone={vi.fn()}
			onCancel={onCancel}
		/>,
		{ wrapper: queryWrapper() },
	);
	const box = screen.getByRole("textbox");
	fireEvent.change(box, { target: { value: "写了很长的评论" } });
	fireEvent.keyDown(box, { key: "Escape", keyCode: 229, isComposing: true });
	// WebKit 在组字结束后补发的那次：isComposing 已是 false
	fireEvent.keyDown(box, { key: "Escape", keyCode: 229 });
	fireEvent.keyDown(box, { key: "Enter", ctrlKey: true, isComposing: true });
	expect(onCancel).not.toHaveBeenCalled();
	expect(fetch).not.toHaveBeenCalled();
	expect(box).toHaveValue("写了很长的评论");

	fireEvent.keyDown(box, { key: "Escape", keyCode: 27 });
	expect(onCancel).toHaveBeenCalledOnce();
});
