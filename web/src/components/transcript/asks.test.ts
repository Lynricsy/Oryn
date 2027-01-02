/** 哪几问能写行数：改动全在它自己那一轮的才写。 */
import { expect, it } from "vitest";
import { soloTurns } from "./asks";
import type { OutlineTurn } from "./turn-rail";

const ask = (entryId: string, seq: number): OutlineTurn => ({
	entryId,
	seq,
	text: "",
	chars: 0,
	edited: true,
});
const turn = (id: string, files: number, reason?: "incomplete") => ({
	turn: id,
	repos: [{ files, ...(reason ? { reason } : {}) }],
});

it("后台任务接着动过文件、快照不全、没有净改动的都不写", () => {
	const asks = ["a", "b", "c", "d", "e"].map((id, i) => ask(id, i));
	const got = soloTurns(asks, [
		turn("old", 2),
		turn("a", 2),
		turn("b", 1),
		turn("auto", 3),
		turn("c", 0, "incomplete"),
		turn("d", 0),
		turn("e", 4),
		turn("auto2", 0),
	]);
	expect([...got]).toEqual(["a", "e"]);
});
