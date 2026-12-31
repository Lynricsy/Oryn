/** 点对话里的线程在旁边打开：哪些点击算、哪些照旧跳转；关掉后焦点回到点开它的地方。 */
import {
	act,
	cleanup,
	fireEvent,
	render,
	screen,
} from "@testing-library/react";
import { type ReactNode, useEffect, useState } from "react";
import { createPortal } from "react-dom";
import { Link, MemoryRouter, useLocation } from "react-router";
import { afterEach, beforeEach, describe, expect, it } from "vitest";
import { threads as fixtureThreads, M9_IDS } from "../../mock/fixtures";
import { indexStore } from "../../state/stores";
import { uiStore } from "../../state/ui";
import { useBeside, useBesideClick } from "./beside";

const HOST = M9_IDS.main;
const WORKER = M9_IDS.spaceWorking;

function Layer({ onBack }: { onBack: () => void }) {
	useEffect(() => document.getElementById("back")?.focus(), []);
	return (
		<button id="back" type="button" onClick={onBack}>
			返回
		</button>
	);
}

function Chat({ on = true }: { on?: boolean }): ReactNode {
	const beside = useBeside(HOST);
	const onClick = useBesideClick(HOST, on);
	const [dialog] = useState(() => document.body);
	return (
		<>
			<div inert={beside !== null} onClickCapture={onClick}>
				<Link to={`/t/${WORKER}`}>线程卡</Link>
				<Link to={`/assistant/b/bot_primary/t/${WORKER}`}>Bot 下的线程</Link>
				<Link to={`/t/${WORKER}?turn=3`}>带定位</Link>
				<Link to={`/t/${HOST}`}>自己</Link>
				<Link to={`/t/${M9_IDS.spaceChat}`}>协调对话</Link>
				<Link to="/projects">项目</Link>
				{createPortal(<Link to={`/t/${WORKER}`}>弹窗里的</Link>, dialog)}
			</div>
			{beside && <Layer onBack={() => uiStore.getState().closeBeside()} />}
			<output>{useLocation().pathname}</output>
		</>
	);
}

const mount = (on?: boolean) =>
	render(
		<MemoryRouter initialEntries={["/assistant"]}>
			<Chat on={on} />
		</MemoryRouter>,
	);
const link = (name: string) => screen.getByRole("link", { name });
const beside = () => uiStore.getState().beside?.id ?? null;
const here = () => screen.getByRole("status").textContent;

beforeEach(() => indexStore.getState().setAll([...fixtureThreads], 1));
afterEach(() => {
	cleanup();
	uiStore.getState().closeBeside();
	indexStore.getState().setAll([], 0);
});

describe("对话旁边打开线程", () => {
	it.each(["线程卡", "Bot 下的线程"])(
		"点「%s」：旁边打开，地址不变",
		(name) => {
			mount();
			fireEvent.click(link(name));
			expect(beside()).toBe(WORKER);
			expect(here()).toBe("/assistant");
		},
	);

	it.each([
		["带定位", `/t/${WORKER}`],
		["自己", `/t/${HOST}`],
		["协调对话", `/t/${M9_IDS.spaceChat}`],
		["项目", "/projects"],
		["弹窗里的", `/t/${WORKER}`],
	])("点「%s」照旧跳转", (name, to) => {
		mount();
		fireEvent.click(link(name));
		expect(beside()).toBeNull();
		expect(here()).toBe(to);
	});

	it("按着 Ctrl / ⌘ 点交给浏览器开新标签页", () => {
		mount();
		fireEvent.click(link("线程卡"), { ctrlKey: true });
		fireEvent.click(link("线程卡"), { metaKey: true });
		expect(beside()).toBeNull();
	});

	it("没有右侧栏的页面不接", () => {
		mount(false);
		fireEvent.click(link("线程卡"));
		expect(beside()).toBeNull();
		expect(here()).toBe(`/t/${WORKER}`);
	});

	it("返回后焦点回到点开它的链接；主人已经在别处时不抢", () => {
		mount();
		const card = link("线程卡");
		fireEvent.click(card);
		fireEvent.click(screen.getByRole("button", { name: "返回" }));
		expect(card).toHaveFocus();

		fireEvent.click(card);
		const elsewhere = link("弹窗里的");
		elsewhere.focus();
		act(() => uiStore.getState().closeBeside());
		expect(elsewhere).toHaveFocus();
	});
});
