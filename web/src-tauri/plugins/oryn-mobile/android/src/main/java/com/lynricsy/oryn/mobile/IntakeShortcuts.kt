package com.lynricsy.oryn.mobile

import android.content.Context
import android.content.Intent
import android.net.Uri
import android.os.PersistableBundle
import androidx.core.app.Person
import androidx.core.content.pm.ShortcutInfoCompat
import androidx.core.content.pm.ShortcutManagerCompat
import androidx.core.graphics.drawable.IconCompat

/**
 * 直达分享目标（Android Sharing Shortcuts，M52 S2）：把落点发布成带 [IntakeRules.CATEGORY] 的 long-lived 动态快捷方式，
 * 系统分享面板的直达行点中后，分享 intent 带 `Intent.EXTRA_SHORTCUT_ID`，[threadFor] 按它查回完整线程 id。
 * 通知的会话快捷方式（[Notifier]）与这里共用 [conversation]，同一线程是同一个快捷方式，彼此覆盖时类别与线程 id 不丢。
 */
object IntakeShortcuts {
  /** 构造会话快捷方式；知道线程 id 时同时登记为直达分享目标。 */
  fun conversation(
    context: Context,
    id: String,
    label: String,
    person: Person,
    icon: IconCompat,
    intent: Intent,
    threadId: String?,
    rank: Int? = null,
  ): ShortcutInfoCompat {
    val b = ShortcutInfoCompat.Builder(context, id)
      .setShortLabel(label)
      .setLongLived(true)
      .setIcon(icon)
      .setPerson(person)
      .setIntent(intent)
    if (IntakeRules.validThread(threadId)) {
      b.setCategories(setOf(IntakeRules.CATEGORY))
      b.setExtras(PersistableBundle().apply { putString(IntakeRules.EXTRA_THREAD, threadId) })
    }
    rank?.let { b.setRank(it) }
    return b.build()
  }

  /**
   * 发布这批直达目标（至多 [IntakeRules.MAX_TARGETS] 个），并移除不在这批里的旧目标；返回成功发布的个数。
   * 头像绘制可能短超时拉一次全局助手头像，必须在后台线程调用。
   */
  fun publish(context: Context, targets: List<IntakeRules.Target>): Int {
    val picked = IntakeRules.pick(targets)
    var published = 0
    picked.forEachIndexed { rank, t ->
      try {
        val bitmap = NotificationAvatarRenderer.render(context, t.avatar)
        val icon = IconCompat.createWithAdaptiveBitmap(NotificationAvatarRenderer.adaptive(bitmap))
        val person = Person.Builder()
          .setKey(t.shortcutId)
          .setName(t.title)
          .setIcon(icon)
          .setImportant(true)
          .build()
        val shortcut = conversation(context, t.shortcutId, t.title, person, icon, intentFor(context, t), t.threadId, rank)
        ShortcutManagerCompat.pushDynamicShortcut(context, shortcut)
        published++
      } catch (e: Exception) {
        EventLog.log(context, "intake.shortcut_error", mapOf("kind" to t.kind, "error" to e.javaClass.simpleName))
      }
    }
    try {
      val existing = ShortcutManagerCompat.getShortcuts(context, ShortcutManagerCompat.FLAG_MATCH_DYNAMIC)
        .map { it.id to it.categories }
      val stale = IntakeRules.stale(existing, picked.map { it.shortcutId }.toSet())
      if (stale.isNotEmpty()) ShortcutManagerCompat.removeDynamicShortcuts(context, stale)
    } catch (e: Exception) {
      EventLog.log(context, "intake.shortcut_error", mapOf("kind" to "remove", "error" to e.javaClass.simpleName))
    }
    return published
  }

  /** 直达分享目标对应的完整线程 id（快捷方式不存在、没登记线程或 id 不合法时 null）。 */
  fun threadFor(context: Context, shortcutId: String?): String? {
    if (shortcutId.isNullOrEmpty()) return null
    return try {
      ShortcutManagerCompat.getShortcuts(
        context,
        ShortcutManagerCompat.FLAG_MATCH_DYNAMIC or ShortcutManagerCompat.FLAG_MATCH_CACHED,
      )
        .firstOrNull { it.id == shortcutId }
        ?.extras
        ?.getString(IntakeRules.EXTRA_THREAD)
        ?.takeIf { IntakeRules.validThread(it) }
    } catch (_: Exception) {
      null
    }
  }

  /** 启动器长按菜单里点这个快捷方式（不经分享）时打开的页面：线程本身，全局助手回首页。 */
  private fun intentFor(context: Context, t: IntakeRules.Target): Intent {
    val link = if (t.kind == "assistant") "oryn://open" else PushPayload.deepLink("/t/${t.threadId}")
    return Intent(Intent.ACTION_VIEW, Uri.parse(link))
      .setPackage(context.packageName)
      .addFlags(Intent.FLAG_ACTIVITY_NEW_TASK or Intent.FLAG_ACTIVITY_SINGLE_TOP)
  }
}
