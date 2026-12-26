# 制作角色：试做材料

只供试做，不合并。

| 位置 | 内容 |
|---|---|
| `SKILL.md`、`references/` | skill 草稿、草稿提示词、角色文件的写法 |
| `FORMAT.md` | 格式和播放器的约定 |
| `scripts/engine.js` | 播放器：骨架、动作、表情、道具、小头像 |
| `assets/style.png` | 出草稿时用的画风参考：现有白狐、猫头鹰、橘猫 |
| `examples/` | 现有 6 个：fox、redfox、owl、snowowl、cat、blackcat。试做：`*-mix` 先出图再画，`*-vec` 直接画，`-e1`、`-e2` 是两次修改，cactus-mix 照照片做，ip-test 是要有主角色时的替代 |

需要 bun、rsvg-convert、ImageMagick、python3（Pillow、numpy）、chromium，都已预装。在本目录下运行：

```sh
bun scripts/check.js 角色.json --out 总览.png              # 检查并出总览图；--draft 摆好.png 时再和草稿比外形、颜色
bun scripts/frames.js 角色.json 动作.png idle,read,done 8   # 把动作按时间切成一格一格；不写动作就是全部，末尾可加 dark
bun scripts/preview.js 角色.json                          # 开本地页看它动；加 --shot 目录 只截浅色、深色两张图
python3 scripts/place.py 草稿.png 摆好.png                 # 草稿摆进台面坐标，另出一张带坐标格的
python3 scripts/drafts.py 三选一.webp 1.png 2.png 3.png    # 拼三张草稿
bun scripts/bad-samples.js                               # 安全检查的坏样本，应当全部拦下
```

出草稿图用 `generate_image`，提示词在 `references/draft-prompt.md`，参考图传 `assets/style.png`。

让独立的 agent 只带这份 skill 做一个角色：

```sh
omp -p --no-session --model <模型> --thinking high --no-tools --tools read,write,edit,bash --no-skills --no-rules --no-context-files --skill <本目录> --auto-approve "用 make-character 技能做一个角色：……"
```

格式和播放器都可以改。部件数、身子的画法、文件大小都不是定死的，`check.js` 里的上限也可以调。
