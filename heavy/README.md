# 重测试搬到 GitHub 上跑

在 GitHub 的机器上跑真实 omp、真实控制面、真实浏览器的用例，不占本机磁盘，也不用等名额。仓库是公开的，标准机器不收费。

## 用法

1. 每个线程开自己的分支，不要共用：`git fetch origin && git switch -c heavy/<线程用途> origin/heavy/base`。不合进 main。
2. 自己的脚本放在 `heavy/<用途>/`。运行时当前目录是**被测提交**的干净检出，`$HEAVY` 是你分支里的 `heavy/` 目录。要往被测树里加测试文件，由脚本自己复制，不要改产品代码。
3. 改 `heavy/plan.json`，提交并推送，就开跑。再推一次会取消上一次。

```json
{
  "ref": "被测提交的完整 40 位提交号",
  "shards": [
    {"name": "next-1", "run": "bash $HEAVY/mine/run.sh desktop", "rounds": 5, "web": true, "minutes": 40},
    {"name": "反例", "run": "bash $HEAVY/mine/run.sh mutant", "rounds": 1, "expectFail": "期望出现在日志里的失败原因"}
  ]
}
```

- `rounds`：同一片里串行跑几遍。`minutes`：整片时限，缺省 60。`web`：为真时先构建网页、装 Playwright 的 Chromium。
- 一次运行同时最多 6 片。各 `heavy/` 分支合计 10 片；PR 检查没有排队时可到 24，单个线程最多 9。以最近一次书面更新为准。
- 每次推之前先看 PR 的检查有没有在排队，并数一遍合计；有排队就退回合计 10 片，正在跑的不停。
- `expectFail`：反例。每一遍都要失败，而且日志匹配这个正则，才算这片通过。新脚本先配一个反例，确认它抓得到问题。

## 看结果

- 每片的页面摘要有逐遍的退出码和用时。`gh run download <运行号>` 取回现场，保留 3 天。
- `done` 文件不在，说明这片超时或被取消，**算没跑完**，不算通过。
- `rounds.tsv` 逐遍结果；`round-N/log.txt` 完整日志；`samples.tsv` 每 5 秒的负载、内存、停顿和落盘耗时；`left.txt` 跑完后残留的进程；`machine.txt` 被测提交、tree、脚本提交、omp 版本、机器规格。
- 用例失败时要留数据库和会话文件，脚本开头加一句 `bash $HEAVY/lib/scene.sh`（对用了 `keepScene` 的夹具有效），会存到 `round-N/scene/`。自己的截图写到 `$HEAVY_ROUND_DIR`。

## 注意

- 仓库公开，日志和现场谁都能看：只用合成数据，不放密钥、真实对话和主人的信息。
- 机器是 4 核 16 GB，比本机慢。判断要等明确的状态，不要靠固定等待；超时先看现场和 `samples.tsv`，不能直接当环境问题。
- 没有 KVM 保证，也没有大规格机器：要核对大容器上限的留在本机。
