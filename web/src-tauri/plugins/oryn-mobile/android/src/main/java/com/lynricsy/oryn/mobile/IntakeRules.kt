package com.lynricsy.oryn.mobile

import org.json.JSONObject

/**
 * 分享进来（M52 S2）的纯规则：哪些 intent 算分享及其来源、直达分享目标的快捷方式 id 与线程 id 的对应、
 * 页面同步来的落点的校验、暂存目录的过期判断。不依赖 Android 类，JVM 单测直接覆盖。
 */
object IntakeRules {
  // 与 android.content.Intent 的常量同值（这里不引 Android 类）
  const val ACTION_SEND = "android.intent.action.SEND"
  const val ACTION_SEND_MULTIPLE = "android.intent.action.SEND_MULTIPLE"
  const val ACTION_PROCESS_TEXT = "android.intent.action.PROCESS_TEXT"

  /** `share` 事件的 `source`：系统分享面板。 */
  const val SOURCE_SHARE = "share"
  /** `share` 事件的 `source`：选中文字菜单「问 Oryn」。 */
  const val SOURCE_TEXT = "text"

  /** `res/xml/shortcuts.xml` 里 `<share-target>` 的类别；带这个类别的动态快捷方式出现在系统分享面板的直达行。 */
  const val CATEGORY = "com.lynricsy.oryn.category.INTAKE"
  /** 快捷方式 extras 里完整线程 id 的键（快捷方式 id 只有线程 id 末 12 位）。 */
  const val EXTRA_THREAD = "com.lynricsy.oryn.threadId"
  /** 全局助手主线的快捷方式 id（与通知的发送者 key 相同）。 */
  const val ASSISTANT_SHORTCUT = "oryn-assistant"
  /** 发布为直达分享目标的落点数。 */
  const val MAX_TARGETS = 4
  /** 暂存的分享至多保留 7 天（进程被杀后内存里的分享槽没了，目录只能按时间清）。 */
  const val STAGE_TTL_MS = 7L * 24 * 60 * 60 * 1000

  private const val MAX_TITLE = 64
  private val THREAD_ID = Regex("^T-[0-9a-fA-F-]{36}$")
  private val STAGE_ID = Regex("^([0-9]+)-[0-9]+$")
  private val KINDS = setOf("thread", "assistant", "bot", "space")

  /** 分享 intent 的来源；不是分享返回 null（`handleIntent` 与 `ShareIntake.intake` 共用这一张白名单）。 */
  fun sourceFor(action: String?): String? = when (action) {
    ACTION_SEND, ACTION_SEND_MULTIPLE -> SOURCE_SHARE
    ACTION_PROCESS_TEXT -> SOURCE_TEXT
    else -> null
  }

  /** 选中文字只带文本；只有分享面板来的 intent 才读文件流。 */
  fun carriesStreams(action: String?): Boolean = action == ACTION_SEND || action == ACTION_SEND_MULTIPLE

  fun validThread(id: String?): Boolean = id != null && THREAD_ID.matches(id)

  /**
   * 快捷方式 id，与通知的会话快捷方式同一规则（`Notifier.pushConversationShortcut`）：全局助手主线是
   * [ASSISTANT_SHORTCUT]，其余是 `oryn-<线程 id 末 12 位>`。同一线程的通知与直达目标因此是同一个快捷方式。
   */
  fun shortcutId(kind: String, threadId: String): String =
    if (kind == "assistant") ASSISTANT_SHORTCUT else "oryn-" + threadId.takeLast(12)

  /** 一个要发布的直达目标。 */
  data class Target(
    val kind: String,
    val threadId: String,
    val title: String,
    val avatar: PushPayload.Avatar,
  ) {
    val shortcutId: String get() = shortcutId(kind, threadId)
  }

  /** 校验页面（经 Rust）给的一项；不合法返回 null。头像缺失或不合法时按类型给缺省头像。 */
  fun target(kind: String?, threadId: String?, title: String?, avatar: JSONObject?): Target? {
    if (kind == null || kind !in KINDS || !validThread(threadId)) return null
    val t = title?.trim()?.take(MAX_TITLE)?.takeIf { it.isNotEmpty() } ?: return null
    val fallback = PushPayload.Avatar(
      kind = if (kind == "assistant") PushPayload.AVATAR_ASSISTANT else PushPayload.AVATAR_THREAD,
    )
    return Target(kind, threadId!!, t, PushPayload.parseAvatar(avatar) ?: fallback)
  }

  /** 按顺序取前 [MAX_TARGETS] 个，快捷方式 id 相同的只取第一个。 */
  fun pick(targets: List<Target>): List<Target> =
    targets.distinctBy { it.shortcutId }.take(MAX_TARGETS)

  /** 要移除的旧直达目标：带 [CATEGORY]、且不在这次发布的 id 里的动态快捷方式。 */
  fun stale(existing: List<Pair<String, Set<String>?>>, keep: Set<String>): List<String> =
    existing.filter { (id, categories) -> categories?.contains(CATEGORY) == true && id !in keep }.map { it.first }

  /** 暂存目录 `share/<毫秒>-<序号>` 是否该清：超过 [STAGE_TTL_MS]，或名字不是壳生成的形状。 */
  fun stageExpired(name: String, now: Long): Boolean {
    val ms = STAGE_ID.matchEntire(name)?.groupValues?.get(1)?.toLongOrNull() ?: return true
    return now - ms > STAGE_TTL_MS
  }
}
