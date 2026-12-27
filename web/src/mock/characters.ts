/**
 * mock 的角色库（与控制面同形）：`GET characters`、`GET | DELETE characters/{id}`、`POST characters/{id}/restore`、
 * `GET characters/{id}/versions`、`POST characters/{id}/versions/{version}/use`。换版、删除、恢复时用着它的 Bot 跟着变。
 */
import type { Schemas } from "../api/client";
import type { MockBots } from "./bots";

type Info = Schemas["CharacterInfo"];

interface Version {
	version: number;
	createdAt: number;
	/** 围巾的颜色：两版只差这一处 */
	scarf: string;
	head: string;
}
interface Entry {
	id: string;
	name: string;
	current: number;
	createdAt: number;
	updatedAt: number;
	deletedAt?: number;
	/** 删除那一刻正在用它的 Bot */
	wornBy: string[];
	versions: Version[];
}

const DAY_MS = 86_400_000;
const KEEP_MS = 30 * DAY_MS;
export const MOCK_CHARACTER_ID = "chr_00000000000000000000MCK001";

const OTTER_1 =
	"data:image/webp;base64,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";
const OTTER_2 =
	"data:image/webp;base64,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";

/** 一只几何形状拼的水獭：部件齐全，全是矢量。 */
function pack(name: string, v: Version) {
	const [fur, cream] = ["#8d6748", "#f3dfc2"];
	const arm = (x: number) => ({
		box: [x - 14, 160, 28, 60],
		svg: `<path d="M${x} 168V210" stroke="${fur}" stroke-width="20" stroke-linecap="round" fill="none"/>`,
		pivot: [x, 168],
		tip: [x, 206],
	});
	const eye = (x: number) => ({
		white: {
			box: [x - 11, 96, 22, 24],
			svg: `<ellipse cx="${x}" cy="108" rx="9" ry="10" fill="#fff"/>`,
			on: "head",
		},
		iris: {
			box: [x - 9, 98, 18, 20],
			svg: `<ellipse cx="${x}" cy="108" rx="6.500" ry="8" fill="#3a2a20"/><circle cx="${x - 2}" cy="105" r="2" fill="#fff"/>`,
			on: "head",
		},
		lash: {
			box: [x - 12, 94, 24, 12],
			svg: `<path d="M${x - 10} 103Q${x} 94 ${x + 10} 103" stroke="#3a2a20" stroke-width="2.200" fill="none"/>`,
			on: "head",
		},
		closed: {
			box: [x - 12, 106, 24, 12],
			svg: `<path d="M${x - 9} 110Q${x} 117 ${x + 9} 110" stroke="#3a2a20" stroke-width="2.200" fill="none"/>`,
			on: "head",
		},
	});
	const brow = (x: number) => ({
		box: [x - 9, 84, 18, 8],
		svg: `<path d="M${x - 6} 89Q${x} 85 ${x + 6} 89" stroke="${fur}" stroke-width="2" fill="none"/>`,
		on: "head",
	});
	const eyes = [eye(148), eye(192)];
	return {
		v: 2,
		name,
		rig: {
			neck: [170, 150],
			face: [170, 105],
			eyes: [
				[148, 116],
				[192, 116],
			],
			brows: [
				[148, 88],
				[192, 88],
			],
			mouth: [170, 128],
		},
		order: [
			"body",
			"@armsBack",
			"scarf",
			"skull",
			"@mouth",
			"@eyes",
			"@brows",
			"@desk",
			"@armsFront",
		],
		parts: {
			body: {
				box: [112, 140, 116, 90],
				svg: `<path d="M118 230C116 170 140 146 170 146S224 170 222 230Z" fill="${fur}"/><ellipse cx="170" cy="212" rx="30" ry="44" fill="${cream}"/>`,
			},
			scarf: {
				box: [124, 142, 92, 30],
				svg: `<rect x="128" y="146" width="84" height="18" rx="9" fill="${v.scarf}"/>`,
			},
			skull: {
				box: [96, 40, 148, 116],
				svg: `<circle cx="112" cy="66" r="13" fill="${fur}"/><circle cx="228" cy="66" r="13" fill="${fur}"/><ellipse cx="170" cy="98" rx="70" ry="54" fill="${fur}"/><ellipse cx="170" cy="124" rx="36" ry="24" fill="${cream}"/><ellipse cx="170" cy="114" rx="8" ry="5.500" fill="#3a2a20"/>`,
				on: "head",
			},
			"mouth:rest": {
				box: [160, 122, 20, 10],
				svg: '<path d="M163 125Q166.500 130 170 125Q173.500 130 177 125" stroke="#3a2a20" stroke-width="1.800" fill="none"/>',
				on: "head",
			},
			"armL:rest": arm(132),
			"armR:rest": arm(208),
			brow0: brow(148),
			brow1: brow(192),
			...Object.fromEntries(
				eyes.flatMap((e, i) =>
					Object.entries(e).map(([k, p]) => [`eye${i}:${k}`, p]),
				),
			),
		},
		avatar: { head: v.head },
	};
}

const json = (body: unknown, status = 200) =>
	new Response(JSON.stringify(body), {
		status,
		headers: { "content-type": "application/json" },
	});
const missing = () => json({ code: "not_found", message: "没有这个角色" }, 404);

export class MockCharacters {
	private readonly bots: Pick<MockBots, "wearers" | "wear">;
	private readonly entries: Entry[];

	constructor(bots: Pick<MockBots, "wearers" | "wear">, now = Date.now()) {
		this.bots = bots;
		this.entries = [
			{
				id: MOCK_CHARACTER_ID,
				name: "耳机水獭",
				current: 2,
				createdAt: now - 6 * DAY_MS,
				updatedAt: now - 2 * DAY_MS,
				wornBy: [],
				versions: [
					{
						version: 1,
						createdAt: now - 6 * DAY_MS,
						scarf: "#4f7f7a",
						head: OTTER_1,
					},
					{
						version: 2,
						createdAt: now - 2 * DAY_MS,
						scarf: "#b23b2e",
						head: OTTER_2,
					},
				],
			},
		];
	}

	handle(p: string, m: string, query: URLSearchParams): Response | null {
		if (p === "/api/v1/characters" && m === "GET")
			return json({
				characters: this.entries
					.filter(
						(e) =>
							(e.deletedAt !== undefined) === (query.get("deleted") === "true"),
					)
					.map((e) => this.info(e)),
			});
		const hit = /^\/api\/v1\/characters\/([^/]+)(?:\/(.+))?$/.exec(p);
		if (!hit) return null;
		const e = this.entries.find((x) => x.id === hit[1]);
		const now = Date.now();
		if (!e) return missing();
		const rest = hit[2] ?? "";
		if (rest === "" && m === "GET")
			return json({
				character: this.info(e),
				pack: pack(e.name, this.current(e)),
			});
		if (rest === "" && m === "DELETE") {
			if (e.deletedAt === undefined) {
				e.wornBy = this.bots.wearers(e.id);
				e.deletedAt = now;
				for (const b of e.wornBy) this.bots.wear(b, {});
			}
			return json(this.info(e));
		}
		if (rest === "restore" && m === "POST") {
			e.deletedAt = undefined;
			for (const b of e.wornBy) this.bots.wear(b, this.look(e), true);
			e.wornBy = [];
			return json(this.info(e));
		}
		if (rest === "versions" && m === "GET")
			return json({
				versions: e.versions.toReversed().map((v) => ({
					version: v.version,
					createdAt: v.createdAt,
					avatar: { head: v.head },
				})),
			});
		const use = /^versions\/(\d+)\/use$/.exec(rest);
		if (use && m === "POST") {
			const version = Number(use[1]);
			if (
				e.deletedAt !== undefined ||
				!e.versions.some((v) => v.version === version)
			)
				return missing();
			e.current = version;
			e.updatedAt = now;
			for (const b of this.bots.wearers(e.id)) this.bots.wear(b, this.look(e));
			return json(this.info(e));
		}
		return null;
	}

	private current(e: Entry): Version {
		const v = e.versions.find((x) => x.version === e.current);
		if (!v) throw new Error("没有这一版");
		return v;
	}

	private look(e: Entry) {
		return { avatarCharacter: e.id, avatarImage: this.current(e).head };
	}

	private info(e: Entry): Info {
		return {
			id: e.id,
			name: e.name,
			version: e.current,
			avatar: { head: this.current(e).head },
			wornBy: this.bots.wearers(e.id),
			createdAt: e.createdAt,
			updatedAt: e.updatedAt,
			...(e.deletedAt === undefined
				? {}
				: { deletedAt: e.deletedAt, purgeAt: e.deletedAt + KEEP_MS }),
		};
	}
}
