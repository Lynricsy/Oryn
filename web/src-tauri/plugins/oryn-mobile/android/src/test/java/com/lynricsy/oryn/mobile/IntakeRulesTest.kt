package com.lynricsy.oryn.mobile

import org.json.JSONObject
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test

class IntakeRulesTest {
  private val thread = "T-01932f6e-8d1a-7c3b-9f2e-0123456789ab"

  @Test
  fun sourceForActions() {
    assertEquals("share", IntakeRules.sourceFor("android.intent.action.SEND"))
    assertEquals("share", IntakeRules.sourceFor("android.intent.action.SEND_MULTIPLE"))
    assertEquals("text", IntakeRules.sourceFor("android.intent.action.PROCESS_TEXT"))
    assertNull(IntakeRules.sourceFor("android.intent.action.VIEW"))
    assertNull(IntakeRules.sourceFor("android.intent.action.MAIN"))
    assertNull(IntakeRules.sourceFor(null))
    // 选中文字只带文本，不读文件流
    assertTrue(IntakeRules.carriesStreams("android.intent.action.SEND"))
    assertTrue(IntakeRules.carriesStreams("android.intent.action.SEND_MULTIPLE"))
    assertFalse(IntakeRules.carriesStreams("android.intent.action.PROCESS_TEXT"))
  }

  /** 与通知的会话快捷方式同一规则，同一线程的通知与直达目标是同一个快捷方式。 */
  @Test
  fun shortcutIdMatchesNotificationTag() {
    assertEquals("oryn-0123456789ab", IntakeRules.shortcutId("thread", thread))
    assertEquals(PushPayload.tagFor("/t/$thread", "n1"), IntakeRules.shortcutId("bot", thread))
    assertEquals(PushPayload.tagFor("/t/$thread", "n1"), IntakeRules.shortcutId("space", thread))
    assertEquals("oryn-assistant", IntakeRules.shortcutId("assistant", thread))
    // 通知按路径查回完整线程 id，登记进快捷方式的 extras
    assertEquals(thread, PushPayload.threadOf("/t/$thread"))
    assertNull(PushPayload.threadOf("/t/x"))
    assertNull(PushPayload.threadOf("/assistant"))
  }

  @Test
  fun targetValidation() {
    val avatar = JSONObject().put("kind", "thread").put("icon", "🦊").put("color", "teal")
    val t = IntakeRules.target("thread", thread, "  标题  ", avatar)!!
    assertEquals("标题", t.title)
    assertEquals("oryn-0123456789ab", t.shortcutId)
    assertEquals("teal", t.avatar.color)
    assertNull(IntakeRules.target("thread", "T-../x", "t", avatar))
    assertNull(IntakeRules.target("thread", null, "t", avatar))
    assertNull(IntakeRules.target("weird", thread, "t", avatar))
    assertNull(IntakeRules.target(null, thread, "t", avatar))
    assertNull(IntakeRules.target("thread", thread, "   ", avatar))
    assertEquals(64, IntakeRules.target("thread", thread, "x".repeat(100), avatar)!!.title.length)
    // 头像缺失或不合法：按类型给缺省
    assertEquals(PushPayload.AVATAR_ASSISTANT, IntakeRules.target("assistant", thread, "A", null)!!.avatar.kind)
    assertEquals(
      PushPayload.AVATAR_THREAD,
      IntakeRules.target("space", thread, "S", JSONObject().put("kind", "nope"))!!.avatar.kind,
    )
  }

  @Test
  fun pickTakesFirstFourDistinctShortcuts() {
    val av = PushPayload.Avatar(kind = PushPayload.AVATAR_THREAD)
    fun t(kind: String, n: Int) =
      IntakeRules.Target(kind, "T-01932f6e-8d1a-7c3b-9f2e-0123456789%02x".format(n), "t$n", av)
    val picked = IntakeRules.pick(
      listOf(t("assistant", 1), t("thread", 2), t("thread", 2), t("assistant", 3), t("bot", 4), t("space", 5), t("thread", 6)),
    )
    assertEquals(listOf("oryn-assistant", "oryn-012345678902", "oryn-012345678904", "oryn-012345678905"), picked.map { it.shortcutId })
  }

  @Test
  fun staleRemovesOnlyOldIntakeTargets() {
    val existing = listOf(
      "oryn-a" to setOf(IntakeRules.CATEGORY),
      "oryn-b" to setOf(IntakeRules.CATEGORY),
      // 没有线程 id 的通知快捷方式不是直达目标，不动
      "oryn-budget" to null,
      "oryn-c" to setOf("other"),
    )
    assertEquals(listOf("oryn-b"), IntakeRules.stale(existing, setOf("oryn-a")))
    assertEquals(listOf("oryn-a", "oryn-b"), IntakeRules.stale(existing, emptySet()))
  }

  @Test
  fun stageExpiry() {
    val now = 1_765_400_000_000L
    val day = 24L * 60 * 60 * 1000
    assertFalse(IntakeRules.stageExpired("${now - day}-1", now))
    assertFalse(IntakeRules.stageExpired("${now - 7 * day}-2", now))
    assertTrue(IntakeRules.stageExpired("${now - 7 * day - 1}-3", now))
    // 不是壳生成的名字：清掉
    assertTrue(IntakeRules.stageExpired("junk", now))
    assertTrue(IntakeRules.stageExpired("../x", now))
  }
}
