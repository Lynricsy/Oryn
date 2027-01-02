/**
 * 项目主页：待办两列时拖动落在哪、线画在哪，上移下移后焦点还在原来那条；没花过钱的项目从打开到稳定，线程卡不换宽度。
 * 拖放、落点的实际位置与排版过程 jsdom 测不出来。
 */
import { expect, type Page, test } from "@playwright/test";

const ORYN = "prj_01JCZ0000000000000000ORYN";
const PATH = `/projects/${ORYN}`;

const ROW = "[data-testid=project-todos] li[data-testid=project-todo-row]";
const order = (page: Page) =>
	page.locator(ROW).evaluateAll((r) => r.map((e) => e.dataset.todo));
const at = async (page: Page, id: string) => {
	const b = await page.locator(`${ROW}[data-todo="${id}"]`).boundingBox();
	if (!b) throw new Error(`没有这一行：${id}`);
	return b;
};

test("待办两列：先排满左列，横着拖、跨列拖、放到空格里都落在画线的地方", async ({
	page,
}, info) => {
	test.skip(info.project.name !== "desktop", "触屏用菜单排序");
	await page.goto(PATH);
	await expect(page.locator(ROW)).toHaveCount(4);
	await page.locator(ROW).first().scrollIntoViewIfNeeded();
	const [a, b, c, d] = (await order(page)) as [string, string, string, string];
	const [A, B, C] = [await at(page, a), await at(page, b), await at(page, c)];
	expect(B.x).toBe(A.x);
	expect(B.y).toBeGreaterThan(A.y);
	expect(C.x).toBeGreaterThan(A.x + A.width - 1);

	const line = page.getByTestId("todo-drop-line");
	/** 拖到某行的上半或下半；回来时已经松手，返回松手前线的中线 */
	const drag = async (
		id: string,
		over: string,
		part: "top" | "bottom" | "below",
	) => {
		const from = await at(page, id);
		const to = await at(page, over);
		await page.mouse.move(from.x + 120, from.y + from.height / 2);
		await page.mouse.down();
		const y =
			part === "top"
				? to.y + 4
				: part === "bottom"
					? to.y + to.height - 4
					: to.y + to.height + 6;
		await page.mouse.move(to.x + 160, y, { steps: 12 });
		const shown = (await line.count()) ? await line.boundingBox() : null;
		await page.mouse.up();
		await expect(line).toHaveCount(0);
		return { line: shown, to };
	};

	// 横着拖：左列第一条放到右列第一条上面
	const r1 = await drag(a, c, "top");
	expect(r1.line?.x).toBeGreaterThan(r1.to.x);
	expect(Math.abs((r1.line?.y ?? 0) - r1.to.y)).toBeLessThan(4);
	await expect.poll(() => order(page)).toEqual([b, a, c, d]);

	// 跨列：右列最后一条放到左列第一条上面
	const r2 = await drag(d, b, "top");
	expect(Math.abs((r2.line?.y ?? 0) - r2.to.y)).toBeLessThan(4);
	await expect.poll(() => order(page)).toEqual([d, b, a, c]);

	// 放到右列最后一条下面
	const r3 = await drag(d, c, "bottom");
	expect(Math.abs((r3.line?.y ?? 0) - (r3.to.y + r3.to.height))).toBeLessThan(
		4,
	);
	await expect.poll(() => order(page)).toEqual([b, a, c, d]);

	// 原地放下：不画线，也不换
	const r4 = await drag(b, a, "top");
	expect(r4.line).toBeNull();
	expect(await order(page)).toEqual([b, a, c, d]);

	// 剩三条时右列下面空一格：放在空格里就是排到最后
	await page.locator(`${ROW}[data-todo="${d}"] input`).click({ force: true });
	await expect.poll(() => order(page)).toEqual([b, a, c]);
	const r5 = await drag(b, c, "below");
	expect(Math.abs((r5.line?.y ?? 0) - (r5.to.y + r5.to.height))).toBeLessThan(
		4,
	);
	await expect.poll(() => order(page)).toEqual([a, c, b]);
});

test("键盘上移下移：顺序对，焦点还在那一条的菜单按钮上", async ({ page }) => {
	await page.goto(PATH);
	await expect(page.locator(ROW)).toHaveCount(4);
	const [a, b, c, d] = (await order(page)) as [string, string, string, string];
	const more = page
		.locator(`${ROW}[data-todo="${b}"]`)
		.getByRole("button", { name: "更多操作" });
	const pick = async (name: string) => {
		await page.keyboard.press("Enter");
		const item = page.getByRole("menuitem", { name });
		await expect(item).toBeVisible();
		await item.focus();
		await page.keyboard.press("Enter");
	};
	await more.focus();
	// 左列最后一条往下是右列第一条
	await pick("下移");
	await expect.poll(() => order(page)).toEqual([a, c, b, d]);
	await expect(more).toBeFocused();
	await pick("上移");
	await expect.poll(() => order(page)).toEqual([a, b, c, d]);
	await expect(more).toBeFocused();
});

test("没花过钱、也没有别的小卡：从打开到稳定，线程卡不换宽度", async ({
	page,
}) => {
	await page.addInitScript((id) => {
		localStorage.setItem("oryn.debug", "1");
		interface Mock {
			threads: Map<string, { projectId?: string; linkedRepos?: unknown }>;
			orbs: Map<string, { projectId?: string }>;
			handleFetch(req: Request): Promise<Response | null>;
		}
		let mock: Mock | undefined;
		Object.defineProperty(globalThis, "__orynMock", {
			configurable: true,
			get: () => mock,
			set(m: Mock) {
				mock = m;
				for (const [k, t] of m.threads)
					if (t.projectId === id) m.threads.delete(k);
				for (const o of m.orbs.values())
					if (o.projectId === id) o.projectId = "x";
				const real = m.handleFetch.bind(m);
				m.handleFetch = async (req) => {
					const res = await real(req);
					const path = new URL(req.url).pathname;
					if (path.endsWith(`/projects/${id}/links`))
						return Response.json({ links: [], linkedBy: [] });
					if (!res || !path.endsWith("/stats/usage")) return res;
					// 读得慢，读完是零
					await new Promise((r) => setTimeout(r, 600));
					const zero = (o: object) =>
						Object.fromEntries(
							Object.entries(o).map(([k, v]) => [
								k,
								typeof v === "number" && k !== "start" ? 0 : v,
							]),
						);
					const body = (await res.json()) as {
						total: object;
						groups: object[];
					};
					return Response.json({
						...body,
						total: zero(body.total),
						groups: body.groups.map(zero),
					});
				};
			},
		});
		const seen = new Set<string>();
		(globalThis as unknown as { __seen: Set<string> }).__seen = seen;
		const tick = () => {
			const spend = document.querySelector(".ph-side > :first-child");
			const card = document.querySelector("[data-testid=project-recent]");
			if (card && spend)
				seen.add(
					`${Math.round(card.getBoundingClientRect().width)}/${Math.round(spend.getBoundingClientRect().height)}`,
				);
			requestAnimationFrame(tick);
		};
		requestAnimationFrame(tick);
	}, ORYN);
	await page.goto(PATH);
	await expect(page.getByTestId("project-spend")).toContainText("0 个回合");
	await page.waitForTimeout(300);
	const seen = await page.evaluate(() => [
		...(globalThis as unknown as { __seen: Set<string> }).__seen,
	]);
	expect(seen).toHaveLength(1);
});
