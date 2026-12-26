# 自己画矢量

先用 `base` 出一张定稿当参考（没有图片服务就凭描述画），再叠坐标格取点：`python3 scripts/grid.py base.png 目录`，得到 `g-all / g-head / g-face / g-body.jpg`。照格子取坐标，不要凭感觉写。

用 `scripts/kit.js` 的画笔写一个 `draw.js`，**不要手写长路径**：每束头发给 4 到 7 个脊线点和粗细，画笔负责圆顺、暗边、亮丝和收锋的墨线。

```js
import { P, curve, ink, lock, shape, flip, ruffle, fur, lin, rad } from "<skill>/scripts/kit.js";
lock("136,48 121,61 111,71 99,71.5", [15,17,11,0], { fill:"url(#hair)", shade:"#e5a855", line:"#a8682f", lw:.6, light:"#fff2c9", gloss:[54,69] }) // 一束：脊线、粗细、颜色
ink("138,104 143,109 150,111 157,109 162,105", 1.7, "#4a251c")          // 收锋的线：睫毛、褶子、轮廓
shape("133,142 150,134 159,130! 171,147!", "#fff")                       // 圆顺的色块，! 是尖角
ruffle("139,160 171,161 203,160", 5, 8, { fill, shade, line })           // 荷叶边、蕾丝
flip("…", 171)                                                          // 左右镜像
lin("hair", 0,34,0,128, [[0,"#edb458"],[.6,"#ffdf8f"],[1,"#f6bf69"]])    // 渐变，写进 <defs>
```

输出 `parts.json`：`{ 部件名: svg 片段 }`，片段里用到的渐变和裁剪放在自己的 `<defs>` 里，id 不重名。然后 `python3 scripts/vpack.py parts.json 角色.json`（需要改转轴、前后顺序时写 `rig.json` 放在旁边）。

## 部件名

画布 340 × 216，正中 x=171，桌沿 y=206，头顶约 y=30，下巴约 y=128。身体、头发、斗篷、袖子都画到 y=226，播放器在桌沿裁掉。

| 部件 | 内容 |
|---|---|
| `backC` `backL` `backR` | 后发：中间垫底，左右两片能各自摆 |
| `body` `neck`… | 身体。`wingL` `wingR` 是盖住手臂的荷叶边或垫肩 |
| `cape` `ribbon` | 斗篷、丝带，会摆 |
| `armL:rest` `handL:rest` | 放在桌上的袖子和手，手单独一层；右边用 `<g transform="matrix(-1 0 0 1 342 0)">` 镜像 |
| `armR:wave` `armL:wave` | 举手，手掌约在 (249,122) |
| `armL:cover` `armR:cover` | 双手抬到嘴前，手约在 (163,115) |
| `armL:hold` `armR:hold` | 双手在胸前捧杯，手约在 (160,163)；`prop:cup` 是杯子 |
| `face` | 脸，含腮红和鼻子，不含眼嘴 |
| `eye0:white` `eye0:iris` `eye0:shine` `eye0:lash` `eye0:low` | 左眼分层，`eye1:*` 是右眼。虹膜画成整圆，播放器按眼白裁 |
| `eye0:closed` `eye0:happy` `eye0:wince` | 闭眼、笑眼、被点到时的 >< |
| `brow0` `brow1` `mouth:rest` `mouth:open` `mouth:sad` `mouth:o` | 眉、嘴 |
| `sideL` `sideR` `lockL` `lockR` `bangs` | 侧发、垂到肩前的发束、刘海 |
| `earL` `earR` `tail` `glasses` `acc` | 有才画。`acc` 是头上的配饰 |
| `desk` | 桌上的东西，不跟人动 |

## 画得精致的要点

- 头发先分主次：两侧大束、中间一束压在上面、夹两三根细的。粗细不要一样，发尖不要排成一条线，不然像梳子。
- 高光是细的亮丝，落在同一高度；不要画成一块块圆角方块。
- 线用同色系的深色，不用黑；外轮廓 0.8，里面 0.45 到 0.6，两头收尖。
- 眼睛五层：眼白带上方阴影、深色虹膜边、上深下亮的渐变、瞳孔、两个高光。上睫毛最粗的地方在中间偏外，外眼角放低就温柔，抬高就凶。
- 眉毛画在刘海上面，颜色比头发深一档，不然小尺寸看不出表情。
- 衣服：褶子从受力点（肘弯、腰、结）放射出来；领口、下巴、发束底下都要有投影。
- 每画一轮就渲染，分别看脸、头发、手、衣服、轮廓、配色，至少改两轮。
- `small`：另画一个 64 × 64 的简化头像（部件名 `small`），只留发型轮廓、大眼睛和一个特征，不要细线。
