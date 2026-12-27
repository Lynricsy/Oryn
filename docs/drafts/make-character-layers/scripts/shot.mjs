// bun scripts/shot.mjs 输出.png '查询串' [页面]
import {$} from "bun";
const [out,qs,page="sheet.html",size="2000,2600"]=Bun.argv.slice(2);
const srv=Bun.serve({port:0,async fetch(r){const p=new URL(r.url).pathname;const f=Bun.file((p.startsWith("/@/")?p.slice(2):import.meta.dir+p));return (await f.exists())?new Response(f):new Response("",{status:404})}});
const {width,height}={width:+size.split(",")[0],height:+size.split(",")[1]};
await $`chromium --headless=new --no-sandbox --use-angle=swiftshader --enable-unsafe-swiftshader --hide-scrollbars --force-device-scale-factor=1 --window-size=${width},${height} --virtual-time-budget=20000 --screenshot=${out} ${"http://127.0.0.1:"+srv.port+"/"+page+"?"+qs}`.quiet().nothrow();
await $`magick ${out} -bordercolor white -border 1 -trim +repage ${out}`.quiet().nothrow(); srv.stop(true); console.log((await $`identify ${out}`.text()).trim());
