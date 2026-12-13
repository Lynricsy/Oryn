package com.lynricsy.oryn.mobile

import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test

class ActivityLinkTest {
  private val url = "http://localhost:7600/t/T-1"
  private val view = "android.intent.action.VIEW"
  private val deepLink = "oryn://go?path=%2Fassistant%2Fb%2Fbot_writer"

  @Test
  fun firstBindIsNotARebind() {
    val l = ActivityLink()
    assertTrue(l.attached)
    assertNull(l.activityCreated(view, deepLink, restored = false, fromHistory = false))
    assertNull(l.webViewBound())
  }

  /** 字体大小等配置变更：wry 自己重建 WebView，不要 Rust 重建窗口；新 WebView 带上原地址。 */
  @Test
  fun configChangeRebindsWithoutAskingForAWindow() {
    val l = ActivityLink()
    l.webViewBound()
    l.destroyed(changingConfigurations = true, url = url)
    assertTrue("配置变更期间 Activity 马上就有", l.attached)
    assertNull(l.activityCreated(view, deepLink, restored = false, fromHistory = false))
    assertEquals(ActivityLink.Rebound(url), l.webViewBound())
  }

  /** 「不保留活动」：进程留着、没有 Activity；新 Activity 要 Rust 重建主窗口，绑定后回到原地址。 */
  @Test
  fun systemDestroyAsksRustForAWindowAndRestoresTheUrl() {
    val l = ActivityLink()
    l.webViewBound()
    l.destroyed(changingConfigurations = false, url = url)
    assertFalse("没有 Activity 时不能调 Rust 的插件命令路径", l.attached)
    assertEquals(ActivityLink.Creation(null), l.activityCreated(null, null, restored = true, fromHistory = false))
    assertEquals(ActivityLink.Rebound(url), l.webViewBound())
    assertTrue(l.attached)
    assertNull(l.activityCreated(view, deepLink, restored = false, fromHistory = false))
  }

  /** 销毁时主框架还没有地址（WebView 尚未加载）：照样重建窗口，只是不指定回到哪页。 */
  @Test
  fun destroyWithoutUrlStillAsksForAWindow() {
    val l = ActivityLink()
    l.webViewBound()
    l.destroyed(changingConfigurations = false, url = null)
    assertEquals(ActivityLink.Creation(null), l.activityCreated(null, null, restored = false, fromHistory = false))
    assertEquals(ActivityLink.Rebound(null), l.webViewBound())
  }

  @Test
  fun newActivityForwardsTheNewLinkSeparatelyFromTheOldPage() {
    for (action in listOf(view, "org.chromium.arc.intent.action.VIEW")) {
      val l = ActivityLink()
      l.webViewBound()
      l.destroyed(changingConfigurations = false, url = url)
      assertEquals(ActivityLink.Creation(deepLink), l.activityCreated(action, deepLink, restored = false, fromHistory = false))
      assertEquals(ActivityLink.Rebound(url), l.webViewBound())
    }
  }

  @Test
  fun restoringAnActivityDoesNotReplayOldLinksOrInterpretSharesAsLinks() {
    val l = ActivityLink()
    l.webViewBound()
    l.destroyed(changingConfigurations = false, url = url)
    val restore = ActivityLink.Creation(null)
    assertEquals(restore, l.activityCreated(view, deepLink, restored = true, fromHistory = false))
    assertEquals(restore, l.activityCreated(view, deepLink, restored = false, fromHistory = true))
    assertEquals(restore, l.activityCreated("android.intent.action.SEND", deepLink, restored = false, fromHistory = false))
    assertEquals(restore, l.activityCreated(view, "https://example.org", restored = false, fromHistory = false))
  }
}
