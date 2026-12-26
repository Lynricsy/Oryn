// 恶意或坏掉的角色文件，每个都必须在入库检查里被拒
import { validate } from "./check.js";
const base = await Bun.file(import.meta.dir + "/../examples/redfox.json").json(); const mk = (f) => { const p = structuredClone(base); f(p); return p; }; const svg = (s) => mk((p) => { p.parts[0].svg = s; });
const C = {
	"脚本标签": svg('<script>alert(1)</script>'), "事件属性": svg('<path d="M0 0L9 9" onload="alert(1)"/>'), "外链图片": svg('<image href="https://evil.example/x.png"/>'),
	"内嵌网页": svg('<foreignObject><iframe src="https://evil.example"/></foreignObject>'), "引用外部图形": svg('<use href="https://evil.example/a.svg#x"/>'), "颜色里藏地址": svg('<path d="M0 0L9 9" fill="url(https://evil.example/a)"/>'),
	"样式属性": svg('<path d="M0 0L9 9" style="background:url(//evil.example)"/>'), "实体": svg('<path d="M0 0L9 9" fill="&#x23;fff"/>'), "提前关闭再插入": svg('</g></svg><img src=x onerror=alert(1)>'), "注释夹带": svg('<!--><script>alert(1)</script>-->'),
	"动画改地址": svg('<animate attributeName="href" to="javascript:alert(1)"/>'), "没引号": svg('<path d=M0,0 fill=red/>'), "颜色变量名越界": mk((p) => { p.colors["x;}body{display:none"] = "#fff"; }), "颜色值夹带样式": mk((p) => { p.colors.c1 = "#fff;background:url(//evil.example)"; }),
	"部件名夹带标记": mk((p) => { p.parts[0].id = '"><script>'; }), "眼睛颜色夹带": mk((p) => { p.face.eye.iris = ['#fff"/><script>', "#fff"]; }), "手臂颜色夹带": mk((p) => { p.arms.color = 'red" onload="x'; }),
	"超大路径": svg(`<path d="M0 0${"L1 1".repeat(4000)}"/>`), "太多图形": svg('<circle cx="1" cy="1" r="1"/>'.repeat(900)), "部件太多": mk((p) => { p.parts = Array.from({ length: 60 }, (_, i) => ({ id: "a" + i, on: "head", svg: '<circle cx="1" cy="1" r="1"/>' })); }),
	"动作序列过长": mk((p) => { p.moves = { done: { tail: { r: Array(5000).fill(1) } } }; }), "坐标是文字": mk((p) => { p.face.eyes = [["1);alert(1)", 1], [2, 2]]; }), "转轴是文字": mk((p) => { p.parts[0].pivot = ["0)", 1]; }), "动作值是文字": mk((p) => { p.moves = { done: { tail: { r: "0)" } } }; }),
	"多余字段": mk((p) => { p.script = "x"; }), "小头像框是文字": mk((p) => { p.avatar = { box: ['0"', 1, 100] }; }), "脖子是文字": mk((p) => { p.neck = ['1"', 2]; }), "手臂宽度是文字": mk((p) => { p.arms.width = '20"'; }), "手的休息位置夹带": mk((p) => { p.arms.rest = [['1"', 2], [3, 4]]; }), "隐藏名单夹带": mk((p) => { p.avatar = { box: [76, -6, 188], hide: "x" }; }), "眼睛形状夹带": mk((p) => { p.face.eye.size = '1"'; }), "眉毛是文字": mk((p) => { p.face.brow = '1"/><script>'; }),
	"名字太长": mk((p) => { p.name = "x".repeat(999); }), "原型链": JSON.parse('{"v":1,"__proto__":{"x":1},"name":"a","parts":[]}'), "空": null, "数组": [],
};
let bad = 0; for (const [k, p] of Object.entries(C)) { let e; try { e = validate(p); } catch (x) { e = null; console.log("崩了", k, x.message); } if (!e?.length) { bad++; console.log("漏过：", k); } }
for (const f of new Bun.Glob("*.json").scanSync(import.meta.dir + "/../examples")) { const e = validate(await Bun.file(import.meta.dir + "/../examples/" + f).json()); if (e.length) console.log("误伤：", f, e.slice(0, 3)); }
console.log(`${Object.keys(C).length} 个坏样本，漏过 ${bad} 个`);
