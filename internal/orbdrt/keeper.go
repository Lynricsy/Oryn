package orbdrt

// 旧镜像建的 orb 里，orbd 永远是建它时的版本，不会完整保存。整个换成新 orbd 又会和镜像里的旧 omp 错配，所以只在保存时让控制面送
// 一份与自己同版本的 orbd 进去代劳（internal/orbs/hold.go）：经旧 orbd 的 /box/exec 运行 `orbd keeper`，它在旧 orbd 之外
// 另起一个 Keeper 模式的 orbd。后者先暂停旧 orbd（否则两边轮流顶掉对方的 link），再以同一台 orb 的身份连上控制面，只做
// 保存。orb 停机即一切复原；不停机而改为继续使用时，它收到 resume.run 后叫醒旧 orbd、自己退出。

// KeeperCommand 是启动 Keeper 的子命令。
const KeeperCommand = "keeper"

// keeperEnv 的值是要暂停的旧 orbd 的 pid。
const keeperEnv = "ORYN_KEEPER"
