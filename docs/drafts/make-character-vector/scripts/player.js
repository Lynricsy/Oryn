// 从对照页抽出矢量五态的固定时刻渲染，去掉实时时钟和厚涂分支。
const sin = Math.sin,
	clamp = (x) => Math.max(0, Math.min(1, x));
function soft(x) {
	x = clamp(x);
	return x * x * (3 - 2 * x);
}
function peak(x, mid, w) {
	return soft(1 - Math.abs(x - mid) / w);
}
const effects = {
	idle: "",
	run: `<g stroke-linejoin="round"><path d="M228 937L257 822Q376 803 459 847Q537 803 659 822L689 937Q573 925 461 955Q341 927 228 937Z" fill="#dca862" stroke="#754337" stroke-width="5"/><path d="M234 921L262 809Q376 787 459 839Q561 790 656 810L683 921Q551 905 459 946Q339 904 234 921Z" fill="#fff1ce" stroke="#855641" stroke-width="4"/><path d="M459 839V945Q451 920 417 823Z" fill="#e5ba83"/><path d="M280 831Q358 819 417 847M276 847Q354 835 420 862M273 863Q354 854 411 877M271 880Q330 872 384 887M498 847Q552 819 631 831M496 863Q577 840 635 848M501 878Q568 855 628 864" stroke="#bb9068" stroke-width="5" stroke-linecap="round" opacity=".74" fill="none"/><path d="M460 940L459 838Q545 762 652 797L676 904Q569 880 460 940Z" id="leaf" fill="#fffae6" stroke="#aa805c" stroke-width="3"/></g>`,
};
// 只在演示播放器里替换手势和嘴形，不改一次生成的主图。
function lifted(left) {
	const sleeve = `<path d="M117 889C52 851 56 716 85 599L220 600Q275 763 209 868Q171 918 117 889Z" fill="#dddff1" stroke="#484367" stroke-width="5"/><path d="M79 657Q91 791 195 774Q178 824 113 812L167 864Q88 865 79 747Z" fill="#a3a8c9"/><path d="M215 635L202 737L186 699L165 730L156 600" fill="#fff9eb"/><path d="M78 642Q155 660 221 632L219 674Q136 705 78 668Z" fill="#323858" stroke="#333251" stroke-width="4"/><path d="M80 659Q156 682 217 649" stroke="#f9cc82" stroke-width="5"/><circle cx="102" cy="666" r="10" fill="#ffcc68" stroke="#835136" stroke-width="3"/>`;
	const hand = `<path d="M110 622Q92 590 78 559L48 501C41 483 59 478 68 489L104 532L82 457C76 433 99 430 107 450L133 514L126 430C124 408 149 405 152 427L164 508L177 445C182 428 203 433 201 453L192 540C222 511 246 528 226 550Q205 581 196 624Z" fill="#ffe3cd" stroke="#8a4a54" stroke-width="5"/><path d="M104 554Q118 593 193 609L189 626H111Z" fill="#f5b5a3"/><path d="M192 539Q149 539 139 575M104 531L109 545M133 514L135 533M164 508L165 526" fill="none" stroke="#cf796c" stroke-width="4"/><path d="M86 605Q147 627 214 600L226 646Q165 671 77 650Z" fill="#fdf7ef" stroke="#534569" stroke-width="5"/>`;
	return `<g transform="${left ? "translate(0 0)" : "translate(918 0) scale(-1 1)"}">${sleeve + hand}</g>`;
}
const mouths = {
	wait: '<ellipse cx="460" cy="478" rx="13" ry="15" fill="#a54d5e" stroke="#6d3446" stroke-width="4"/>',
	err: '<path d="M425 491Q460 445 495 491Q458 471 425 491" fill="#7c3d4a" stroke="#67354b" stroke-width="3"/>',
	run: '<path d="M443 479Q461 474 477 479" stroke="#824655" stroke-width="5"/>',
	done: '<path d="M417 459Q460 478 503 459C493 526 428 526 417 459" fill="#943f55" stroke="#693649" stroke-width="4"/><path d="M431 489Q460 472 489 489Q460 524 431 489" fill="#ff9c9e"/>',
};
class Keeper {
	constructor(root) {
		this.nodes = {};
		for (const el of root.querySelectorAll("g[id]")) this.nodes[el.id] = el;
		this.nodes.book.insertAdjacentHTML("afterend", '<g id="pages"></g>');
		this.nodes.pages = this.nodes.book.nextElementSibling;
		this.nodes.mouth.insertAdjacentHTML("afterend", '<g id="expression"></g>');
		this.nodes.expression = this.nodes.mouth.nextElementSibling;
		for (const key of ["left", "right"]) {
			this.nodes[key].insertAdjacentHTML(
				"afterend",
				`<g id="${key}Up">${lifted(key === "left")}</g>`,
			);
			this.nodes[key + "Up"] = this.nodes[key].nextElementSibling;
		}
		this.nodes.shut.removeAttribute("opacity");
	}
	draw(m, previous, a) {
		this.nodes.pages.innerHTML = m === "run" ? effects.run : "";
		this.nodes.expression.innerHTML = mouths[m] || "";
		this.nodes.mouth.style.visibility = mouths[m] ? "hidden" : "visible";
		const s = a + 1.47;
		const p = soft(a / 0.42),
			q = soft(a / 0.63),
			h = soft(a / 0.8);
		const mix = (mode, k = p) =>
			(m === mode ? k : 0) + (previous === mode ? 1 - k : 0);
		const work = mix("run"),
			wait = mix("wait"),
			fail = mix("err"),
			win = mix("done");
		const sw = sin(s * 1.49) + 0.22 * sin(s * 2.32),
			breath = sin(1.68 * s) + 0.26 * sin(3.14 * s);
		const pulse = sin(6.7 * a),
			bounce = Math.exp(-2.6 * a) * sin(9 * a);
		const lift = win * (1.4 + 2.4 * bounce);
		const angle = (k) =>
			mix("run", k) * (4.4 + 0.9 * pulse) -
			mix("wait", k) * 6.6 +
			mix("err", k) * (5 + 9 * bounce) -
			mix("done", k) * (2.8 + 10 * bounce);
		const turn = angle(p) + sw * 0.86,
			drag = angle(q) - angle(p);
		const layer = (id, x, y, r, cx, cy, sx = 1, sy = 1) =>
			this.nodes[id].setAttribute(
				"transform",
				`translate(${x.toFixed(2)} ${y.toFixed(2)}) rotate(${r.toFixed(2)} ${cx} ${cy}) translate(${cx} ${cy}) scale(${sx.toFixed(4)} ${sy.toFixed(4)}) translate(${-cx} ${-cy})`,
			);
		const dx = sw * 2 + wait * 5 + work * 7 - fail * 6,
			dy =
				breath * 4 +
				work * (28 + pulse * 3) +
				fail * 41 +
				wait * 21 +
				win * 13 -
				lift * 3;
		layer(
			"body",
			dx * 0.44,
			0,
			turn * 0.21,
			476,
			930,
			1,
			1 - breath * 0.009 - 0.031 * fail,
		);
		layer("head", dx, dy, turn, 473, 531, 1, 1 - 0.026 * work - 0.024 * fail);
		const trail = angle(h) - angle(q);
		layer("back", 0, 0, drag * 0.29 + sw * 0.38, 464, 194);
		layer("bangs", 0, 0, drag * 0.18 + breath * 0.38, 468, 103);
		layer("lockL", 0, 0, drag * 0.49 + sw * 0.79, 242, 311);
		layer("lockR", 0, 0, drag * 0.45 + breath * 0.79, 683, 316);
		layer(
			"cape",
			0,
			0,
			drag * 0.2 + 0.5 * sw,
			470,
			590,
			1 + breath * 0.004,
			1 + breath * 0.007,
		);
		layer(
			"ribbon",
			0,
			0,
			trail * 0.7 + sw * 1.4 - pulse * work * 1.1 + win * 4 * bounce,
			474,
			610,
		);
		layer(
			"left",
			work * (29 + pulse * 6),
			-work * (31 + 10 * pulse) - win * 19,
			work * (-7 + pulse * 3) - wait * 3 - win * 6,
			171,
			882,
		);
		layer(
			"right",
			-work * 43 - wait * 27 - win * 26 - fail * 10,
			-work * (27 - 10 * pulse) -
				wait * 39 -
				win * (59 + 29 * bounce) -
				fail * 16,
			work * (7 - pulse * 3) + wait * 10 + win * (14 + 14 * bounce),
			713,
			876,
		);
		layer(
			"lamp",
			0,
			0,
			sw * 0.24 + trail * 0.23 + win * bounce * 3.8,
			914,
			987,
		);
		this.nodes.glow.style.opacity = (
			0.64 +
			0.15 * breath +
			0.1 * sw +
			0.1 * wait +
			0.08 * win
		).toFixed(2);
		const closed =
			peak(s, 2, 0.17) > 0.62 || win > 0.68 || (fail > 0.75 && a < 1.15);
		this.nodes.eyes.style.visibility = closed ? "hidden" : "visible";
		this.nodes.shut.style.visibility = closed ? "visible" : "hidden";
		for (const id of ["left", "right"]) {
			const up = win + (id === "right" ? wait : 0),
				sign = id === "right" ? 1 : -1;
			this.nodes[id].style.visibility = up > 0.35 ? "hidden" : "visible";
			this.nodes[id + "Up"].style.visibility = up > 0.35 ? "visible" : "hidden";
			layer(
				id + "Up",
				-sign * 25,
				190 * (1 - up) - win * (45 + 15 * bounce),
				sign * ((1 - up) * 26 + win * (6 + pulse * 6) + wait * (3 + sw * 5)),
				id === "left" ? 157 : 761,
				855,
			);
		}
		if (fail > 0) {
			layer("body", 0, 0, 0, 460, 907, 1, 1 - fail * 0.18);
			layer("cape", 0, 8 * fail, -fail * 5, 470, 600, 1.02, 1 - fail * 0.06);
			layer("head", dx, dy + fail * 31, turn, 473, 531, 1, 0.98);
			layer("left", 26 * fail, 5, -10 * fail, 171, 882);
			layer("right", -29 * fail, 2, 11 * fail, 713, 876);
		}
		if (m === "run") {
			this.nodes.leaf = this.nodes.pages.firstElementChild.lastElementChild;
			const pageTurn = soft((a % 2.65) / 1.28);
			layer(
				"leaf",
				0,
				0,
				0,
				459,
				940,
				Math.cos(Math.PI * pageTurn),
				1 + sin(Math.PI * pageTurn) * 0.43,
			);
			this.nodes.pages.style.opacity = String(soft(p * 1.9));
		}
	}
}
