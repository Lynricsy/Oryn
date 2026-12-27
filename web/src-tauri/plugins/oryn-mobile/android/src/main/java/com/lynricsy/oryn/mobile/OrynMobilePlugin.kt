package com.lynricsy.oryn.mobile

import android.Manifest
import android.app.Activity
import android.content.ClipData
import android.content.ComponentName
import android.content.Context
import android.content.Intent
import android.content.pm.ActivityInfo
import android.content.pm.ApplicationInfo
import android.content.res.Configuration
import android.graphics.Color
import android.os.Build
import android.os.Parcelable
import android.provider.Settings
import android.view.RoundedCorner
import android.view.View
import android.webkit.CookieManager
import android.webkit.WebView
import android.widget.Toast
import androidx.appcompat.app.AppCompatActivity
import androidx.core.content.FileProvider
import androidx.core.graphics.Insets as CoreInsets
import androidx.core.view.ViewCompat
import androidx.core.view.WindowCompat
import androidx.core.view.WindowInsetsCompat
import androidx.webkit.WebViewCompat
import app.tauri.annotation.Command
import app.tauri.annotation.InvokeArg
import app.tauri.annotation.Permission
import app.tauri.annotation.PermissionCallback
import app.tauri.annotation.TauriPlugin
import app.tauri.plugin.Invoke
import app.tauri.plugin.JSObject
import app.tauri.plugin.Plugin
import org.json.JSONObject
import org.unifiedpush.android.connector.UnifiedPush
import java.io.File

@InvokeArg
class ServerArgs {
  lateinit var server: String
}

@InvokeArg
class VaultSetArgs {
  lateinit var server: String
  lateinit var token: String
}

@InvokeArg
class NotifyArgs {
  var id: String = ""
  lateinit var title: String
  var body: String = ""
  lateinit var path: String
  var lang: String? = null
  var timestamp: Long? = null
  var avatar: JSObject? = null
}

@InvokeArg
class AssistantAvatarSyncArgs {
  var icon: String? = null
  var image: String? = null
}

@InvokeArg
class OrientationArgs {
  /** `landscape` / `portrait`；null 还给系统。 */
  var to: String? = null
}

@InvokeArg
class ClearNotificationsArgs {
  /** 线程路径（`/t/<id>`）时只清该线程；null 清本应用的全部消息通知。 */
  var path: String? = null
}

@InvokeArg
class PushEnableArgs {
  var vapid: String? = null
  /** `default`（gms 包走 FCM、foss 包走 UnifiedPush）或 `unifiedpush`（gms 包手动切换）。 */
  var transport: String? = null
}

@InvokeArg
class PushSyncedArgs {
  lateinit var endpoint: String
  lateinit var id: String
  lateinit var server: String
}

@InvokeArg
class ChromeArgs {
  var dark: Boolean = false
  lateinit var color: String
}

@InvokeArg
class IdArgs {
  lateinit var id: String
}

@InvokeArg
class TextArgs {
  lateinit var text: String
}

@InvokeArg
class ShareSheetFileArg {
  lateinit var path: String
  var name: String = ""
  var mime: String = ""
}

@InvokeArg
class ShareSheetAnchorArg {
  var x: Double = 0.0
  var y: Double = 0.0
  var w: Double = 0.0
  var h: Double = 0.0
}

@InvokeArg
class ShareSheetArgs {
  var title: String? = null
  var text: String? = null
  var url: String? = null
  var files: Array<ShareSheetFileArg> = arrayOf()
  /** Android 的选择器不用锚点（底部弹出）；只为解析 Rust 给的整份参数。 */
  var anchor: ShareSheetAnchorArg? = null
}

@InvokeArg
class IntakeTargetArg {
  var kind: String = ""
  var threadId: String = ""
  var title: String = ""
  var avatar: JSObject? = null
}

@InvokeArg
class IntakeTargetsArgs {
  var targets: Array<IntakeTargetArg> = arrayOf()
}

/**
 * Oryn 的原生能力（只供 Rust 经 `run_mobile_plugin` 调用；插件的 JS 命令表为空，远程页面调不到）。
 * Kotlin → Rust 的事件统一经 `trigger("event", {type, …})`：resume / stop / push / pushchallenge / share / insets / recreated / activity。
 *
 * 插件对象与进程同寿：Tauri 只在第一个 WebView 出现时调一次 [load]。Activity 因未声明的配置变更（字体大小等）
 * 重建时，wry 在新 Activity 里重建 WebView，插件却不会再收到 [load]（代码审查第 1 条）。所以这里不把 Activity /
 * WebView 当构造参数用到底：`MainActivity.onWebViewCreate` 每次建 WebView 都调 [webViewCreated]，
 * 插件改绑到新的 Activity 与 WebView，重新装下载监听、第三方 Cookie、inset 监听与系统栏颜色，并告诉 Rust 重建前所在的页面。
 * Activity 被系统销毁（不是配置变更）时进程保留、Rust 的主窗口没了：`MainActivity.onCreate` 调 [activityCreated]，
 * 插件报 `activity` 让 Rust 为新 Activity 重建主窗口，之后同样走 [webViewCreated]。
 */
@TauriPlugin(
  permissions = [Permission(strings = [Manifest.permission.POST_NOTIFICATIONS], alias = "notifications")],
)
class OrynMobilePlugin(initial: Activity) : Plugin(initial) {
  /** 当前的 Activity（重建后换成新的）。 */
  @Volatile private var activity: Activity = initial
  /** 当前绑定的主 WebView。 */
  private var webView: WebView? = null
  /** 与 Activity 的对应：配置变更 / 系统销毁、销毁前所在页面（见 [ActivityLink]）。 */
  private val link = ActivityLink()
  @Volatile private var insets: ViewportInsets = ViewportInsets.ZERO
  private var insetsEmitScheduled = false
  private var pendingInsets: ViewportInsets? = null
  /** 冷启动时 Rust 还没注册监听就到达的分享，注册后补发（见 [ShareHandoff]）。 */
  private val shares = ShareHandoff<JSObject>(emit = { share ->
    val o = JSObject()
    o.put("type", "share")
    o.put("share", share)
    trigger("event", o)
  })

  init {
    instance = this
  }

  companion object {
    private const val INTENT_CONSUMED = "com.lynricsy.oryn.mobile.share.consumed"
    private val COLOR = Regex("^#[0-9a-fA-F]{6}$")

    @Volatile var instance: OrynMobilePlugin? = null
      private set
    /** App 是否在前台（onResume ~ onStop），推送据此决定是否发系统通知。 */
    @Volatile var visible = false

    /**
     * 推送状态变了（新令牌 / 新端点 / 注册失败）：Rust 在跑就交给它重取并同步；
     * 进程里只有推送服务（没有 Activity，也就没有 Rust 的监听）时排一个后台登记任务（代码审查第 6 条）。
     */
    fun pushChanged(context: Context) {
      val p = instance
      // 没有 Activity 时 Rust 调不了插件命令（重取推送状态会失败）：同样走后台任务
      if (p != null && p.link.attached && p.hasListener("event")) {
        val o = JSObject()
        o.put("type", "push")
        o.put("state", PushStore.state(context))
        p.trigger("event", o)
      } else {
        PushSync.schedule(context)
      }
    }

    /** 官方推送网关的 challenge 推送到了（gms 的 `OrynFcmService`）：交给 Rust 完成授权。Rust 不在跑时丢弃（登记只在前台进行）。 */
    fun pushChallenge(context: Context, challengeId: String, nonce: String) {
      val p = instance
      if (p == null || !p.hasListener("event")) {
        EventLog.log(context, "push.challenge_dropped")
        return
      }
      val o = JSObject()
      o.put("type", "pushchallenge")
      o.put("challengeId", challengeId)
      o.put("nonce", nonce)
      p.trigger("event", o)
    }

    /** `MainActivity.onWebViewCreate`：每个新建的主 WebView（含 Activity 重建后的）都走这里。 */
    fun webViewCreated(activity: AppCompatActivity, webView: WebView) {
      instance?.bind(activity, webView)
    }

    /**
     * `MainActivity.onCreate`（`super.onCreate` 之后：tao / wry 已登记这个 Activity）。先前的 Activity 被系统销毁、
     * 进程留着时，Rust 那边已经没有主窗口：报 `activity` 让它为这个 Activity 重建，WebView 建好后照常走 [webViewCreated]。
     * 冷启动时插件还没创建，配置变更重建时窗口还在，都不报。
     */
    fun activityCreated(activity: AppCompatActivity, restored: Boolean) {
      val p = instance ?: return
      val intent = activity.intent
      val creation = p.link.activityCreated(
        intent?.action,
        intent?.dataString,
        restored,
        fromHistory = ((intent?.flags ?: 0) and Intent.FLAG_ACTIVITY_LAUNCHED_FROM_HISTORY) != 0,
      ) ?: return
      p.activity = activity
      EventLog.log(activity, "plugin.activity")
      p.trigger("event", JSObject().apply {
        put("type", "activity")
        creation.url?.let { put("url", it) }
      })
    }
  }

  override fun load(webView: WebView) {
    bind(activity, webView)
    migrateToFcm(activity)
    val app = activity.applicationContext
    Thread { ShareIntake.sweep(app) }.start()
  }

  /**
   * 用户决定 D5：此前启用了 UnifiedPush 的 gms 用户升级后改走网关 FCM（[PushStore.channelFor]）。这些用户从没取过 FCM 令牌，
   * 这里补取一次并注销 UnifiedPush；令牌到了经 [pushChanged] 交给 Rust，Rust 先删掉服务器上旧的 Web Push 订阅再走网关登记。
   */
  private fun migrateToFcm(act: Activity) {
    val fcm = Fcm.bridge ?: return
    if (!PushStore.isEnabled(act) || PushStore.preferUp(act) || PushStore.fcmToken(act) != null) return
    EventLog.log(act, "push.migrate", mapOf("to" to "fcm"))
    unregisterUnifiedPush(act)
    val app = act.applicationContext
    fcm.token(app) { token, error ->
      PushStore.setFcmToken(app, token)
      if (token == null) PushStore.setError(app, error ?: "fcm_token")
      pushChanged(app)
    }
  }

  /** 绑定到（新的）Activity 与 WebView；同一个 WebView 重复调用无副作用。在 UI 线程上调用。 */
  private fun bind(act: Activity, wv: WebView) {
    if (wv === webView) return
    activity = act
    webView = wv
    // portal iframe 与主站不同站点时也要带 Cookie
    CookieManager.getInstance().setAcceptThirdPartyCookies(wv, true)
    wv.setDownloadListener { url, userAgent, contentDisposition, mimeType, _ ->
      Downloads.start(act.applicationContext, url, userAgent, contentDisposition, mimeType)
    }
    installInsets(act)
    applyChrome(initialDark(), initialColor())
    Notifier.ensureChannel(act)
    handleIntent(act.intent)
    val rebound = link.webViewBound() ?: return
    EventLog.log(act, "plugin.rebound", mapOf("recreated" to true))
    val o = JSObject()
    o.put("type", "recreated")
    o.put("url", rebound.url ?: JSONObject.NULL)
    trigger("event", o)
  }

  // ---- 生命周期 ----

  override fun onResume(activity: AppCompatActivity) {
    this.activity = activity
    visible = true
    Notifier.cancelAll(activity)
    trigger("event", JSObject().apply { put("type", "resume") })
  }

  override fun onStop(activity: AppCompatActivity) {
    visible = false
    trigger("event", JSObject().apply { put("type", "stop") })
  }

  override fun onDestroy(activity: AppCompatActivity) {
    visible = false
    // 记下主框架所在页面，新 WebView 绑定时让 Rust 恢复到这里；不是配置变更时 Rust 的主窗口也随之没了（见 [ActivityLink]）
    if (activity === this.activity) {
      val changing = activity.isChangingConfigurations
      val url = webView?.url
      // NM1-10：及时释放旧 WebView 引用，避免进程驻留后台期间泄漏已销毁 Activity 的整棵视图树。
      webView = null
      insetsEmitScheduled = false
      pendingInsets = null
      EventLog.log(activity, "plugin.destroy", mapOf("changingConfigurations" to changing, "finishing" to activity.isFinishing))
      link.destroyed(changing, url)
    }
  }

  override fun onNewIntent(intent: Intent) {
    handleIntent(intent)
  }

  /** Rust 注册监听后补发冷启动时错过的分享与当前 inset。 */
  @Command
  override fun registerListener(invoke: Invoke) {
    super.registerListener(invoke)
    shares.attach()
    if (insets != ViewportInsets.ZERO) emitInsets(insets)
  }

  // ---- 命令（2.2 的表） ----

  @Command
  fun deviceInfo(invoke: Invoke) {
    val act = activity
    val o = JSObject()
    o.put("name", "${Build.MANUFACTURER} ${Build.MODEL}".trim())
    o.put("sdkInt", Build.VERSION.SDK_INT)
    o.put("webviewVersion", WebViewCompat.getCurrentWebViewPackage(act)?.versionName ?: "")
    o.put("debuggable", act.applicationInfo.flags and ApplicationInfo.FLAG_DEBUGGABLE != 0)
    o.put("eventLogPath", EventLog.path(act) ?: JSONObject.NULL)
    val snap = insets.toJson()
    o.put("insets", snap.getJSONObject("insets"))
    o.put("safeArea", snap.getJSONObject("safeArea"))
    o.put("cornerRadii", snap.getJSONObject("cornerRadii"))
    invoke.resolve(o)
  }

  @Command
  fun vaultGet(invoke: Invoke) {
    val args = invoke.parseArgs(ServerArgs::class.java)
    invoke.resolve(JSObject().apply { put("token", Vault.get(activity, args.server) ?: JSONObject.NULL) })
  }

  @Command
  fun vaultSet(invoke: Invoke) {
    val args = invoke.parseArgs(VaultSetArgs::class.java)
    Vault.set(activity, args.server, args.token)
    invoke.resolve()
  }

  @Command
  fun vaultDelete(invoke: Invoke) {
    val args = invoke.parseArgs(ServerArgs::class.java)
    Vault.delete(activity, args.server)
    invoke.resolve()
  }

  @Command
  fun notify(invoke: Invoke) {
    val a = invoke.parseArgs(NotifyArgs::class.java)
    val avatar = PushPayload.parseAvatar(a.avatar)
    val model = PushPayload.Model(
      id = a.id,
      title = a.title,
      body = a.body,
      path = a.path,
      tag = PushPayload.tagFor(a.path, a.id),
      timestamp = a.timestamp?.takeIf { it > 0L } ?: 0L,
      avatar = avatar,
    )
    val reason = Notifier.post(activity, model, a.lang)
    val o = JSObject()
    o.put("posted", reason == null)
    if (reason != null) o.put("reason", reason)
    invoke.resolve(o)
  }

  @Command
  fun syncAssistantAvatar(invoke: Invoke) {
    val a = invoke.parseArgs(AssistantAvatarSyncArgs::class.java)
    NotificationAvatarRenderer.updateAssistantCache(
      activity,
      PushPayload.Avatar(
        kind = PushPayload.AVATAR_ASSISTANT,
        icon = a.icon?.takeIf { it.isNotEmpty() },
        image = a.image?.takeIf { it.isNotEmpty() },
      ),
    )
    invoke.resolve()
  }

  @Command
  fun pushState(invoke: Invoke) {
    invoke.resolve(PushStore.state(activity))
  }

  @Command
  fun pushEnable(invoke: Invoke) {
    if (!PushStore.notificationsAllowed(activity)) {
      PushStore.markAsked(activity)
      requestPermissionForAlias("notifications", invoke, "pushPermissionCallback")
      return
    }
    enablePush(invoke)
  }

  /** 授权框关闭后（无论结果）继续启用；没授权时状态里的 permission 会如实反映。 */
  @PermissionCallback
  fun pushPermissionCallback(invoke: Invoke) {
    enablePush(invoke)
  }

  /**
   * 启用推送，两条通道互斥：`transport` 为 `unifiedpush` 或本包不带 FCM 时走 UnifiedPush，并先删掉 FCM 令牌与接收端密钥；
   * 否则走 FCM（经官方推送网关），并先注销 UnifiedPush。只有手动切到 UnifiedPush 才记下 `preferUp`。
   */
  private fun enablePush(invoke: Invoke) {
    val args = invoke.parseArgs(PushEnableArgs::class.java)
    val act = activity
    val fcm = Fcm.bridge
    val wantUp = args.transport == "unifiedpush" || fcm == null
    PushStore.setError(act, null)
    PushStore.setPreferUp(act, fcm != null && wantUp)
    if (!wantUp) {
      unregisterUnifiedPush(act)
      PushStore.setEnabled(act, true)
      EventLog.log(act, "push.enable", mapOf("channel" to "fcm"))
      fcm.token(act) { token, error ->
        PushStore.setFcmToken(act, token)
        if (token == null) PushStore.setError(act, error ?: "fcm_token")
        // state() 顺带生成 FCM 的接收端密钥（随授权一起登记）
        invoke.resolve(PushStore.state(act))
      }
      return
    }
    if (fcm != null) {
      fcm.delete(act)
      PushStore.setFcmToken(act, null)
      FcmKeys.clear(act)
    }
    act.runOnUiThread {
      UnifiedPush.tryUseCurrentOrDefaultDistributor(act) { ok ->
        PushStore.setEnabled(act, true)
        if (ok) {
          try {
            UnifiedPush.register(act, messageForDistributor = "Oryn", vapid = args.vapid)
          } catch (e: Exception) {
            PushStore.setError(act, "vapid_invalid")
          }
        }
        EventLog.log(act, "push.enable", mapOf("channel" to if (ok) "unifiedpush" else null))
        invoke.resolve(PushStore.state(act))
      }
    }
  }

  /** 注销 UnifiedPush（尽力而为；没有分发器时什么也不做）。 */
  private fun unregisterUnifiedPush(context: Context) {
    try {
      if (UnifiedPush.getSavedDistributor(context) != null) UnifiedPush.unregister(context)
    } catch (_: Exception) {
    }
  }

  @Command
  fun pushDisable(invoke: Invoke) {
    val act = activity
    try {
      if (UnifiedPush.getSavedDistributor(act) != null) UnifiedPush.unregister(act)
    } catch (_: Exception) {
    }
    Fcm.bridge?.delete(act)
    PushStore.clear(act)
    FcmKeys.clear(act)
    EventLog.log(act, "push.disable")
    invoke.resolve(PushStore.state(act))
  }

  @Command
  fun pushMarkSynced(invoke: Invoke) {
    val args = invoke.parseArgs(PushSyncedArgs::class.java)
    PushStore.markSynced(activity, args.endpoint, args.id, args.server)
    invoke.resolve()
  }

  @Command
  fun openNotificationSettings(invoke: Invoke) {
    val act = activity
    val intent = Intent(Settings.ACTION_APP_NOTIFICATION_SETTINGS)
      .putExtra(Settings.EXTRA_APP_PACKAGE, act.packageName)
      .addFlags(Intent.FLAG_ACTIVITY_NEW_TASK)
    act.runOnUiThread { act.startActivity(intent) }
    invoke.resolve()
  }

  /** 请系统转到指定方向并停在那里（左右两边都算横屏），用户锁着竖屏也转；null 还给系统。 */
  @Command
  fun setOrientation(invoke: Invoke) {
    val want = when (invoke.parseArgs(OrientationArgs::class.java).to) {
      "landscape" -> ActivityInfo.SCREEN_ORIENTATION_SENSOR_LANDSCAPE
      "portrait" -> ActivityInfo.SCREEN_ORIENTATION_PORTRAIT
      else -> ActivityInfo.SCREEN_ORIENTATION_UNSPECIFIED
    }
    val act = activity
    act.runOnUiThread { act.requestedOrientation = want }
    invoke.resolve()
  }

  /** 清掉通知栏里已显示的消息通知：给线程路径只清该线程，不给清全部（页面在线程已读时调用）。 */
  @Command
  fun clearNotifications(invoke: Invoke) {
    val args = invoke.parseArgs(ClearNotificationsArgs::class.java)
    Notifier.clear(activity, args.path)
    invoke.resolve()
  }

  @Command
  fun setChrome(invoke: Invoke) {
    val args = invoke.parseArgs(ChromeArgs::class.java)
    if (!COLOR.matches(args.color)) {
      invoke.reject("invalid color")
      return
    }
    applyChrome(args.dark, Color.parseColor(args.color))
    invoke.resolve()
  }

  @Command
  fun clearHistory(invoke: Invoke) {
    activity.runOnUiThread { webView?.clearHistory() }
    invoke.resolve()
  }

  @Command
  fun shareAck(invoke: Invoke) {
    val args = invoke.parseArgs(IdArgs::class.java)
    val app = activity.applicationContext
    Thread { ShareIntake.ack(app, args.id) }.start()
    invoke.resolve()
  }

  /**
   * 把页面同步来的落点（Rust 已截到前 4 个带线程的）发布为直达分享目标，并移除不在其中的旧目标（M52 S2）。
   * 头像绘制可能短超时拉一次全局助手头像，放到后台线程，做完再应答实际发布的个数。
   */
  @Command
  fun intakeTargetsSet(invoke: Invoke) {
    val args = invoke.parseArgs(IntakeTargetsArgs::class.java)
    val targets = args.targets.mapNotNull { IntakeRules.target(it.kind, it.threadId, it.title, it.avatar) }
    val app = activity.applicationContext
    Thread {
      val published = IntakeShortcuts.publish(app, targets)
      invoke.resolve(JSObject().apply { put("published", published) })
    }.start()
  }

  @Command
  fun toast(invoke: Invoke) {
    val args = invoke.parseArgs(TextArgs::class.java)
    val act = activity
    act.runOnUiThread { Toast.makeText(act, args.text, Toast.LENGTH_SHORT).show() }
    invoke.resolve()
  }

  /**
   * 系统分享面板（M52 分享出去）：`ACTION_SEND` / `ACTION_SEND_MULTIPLE` 套 `Intent.createChooser`。
   * 文件是 Rust 暂存在 `cacheDir/share-out/<token>/` 里的（Rust 已按当前批的 token 校验），这里再按规范路径确认一次，
   * 经 FileProvider 的 `share-out` cache-path 只读授权。系统不回报选择器里的取消：启动成功即应答 `shared`。
   */
  @Command
  fun share(invoke: Invoke) {
    val args = invoke.parseArgs(ShareSheetArgs::class.java)
    val act = activity
    val root = File(act.cacheDir, ShareOut.DIR)
    val files = args.files.map { File(it.path) }
    if (files.any { !it.isFile || !ShareOut.isUnder(root, it) }) {
      invoke.reject("invalid_file")
      return
    }
    val uris = try {
      files.map { FileProvider.getUriForFile(act, "${act.packageName}.fileprovider", it) }
    } catch (_: IllegalArgumentException) {
      invoke.reject("unsupported")
      return
    }
    val send = Intent(if (uris.size > 1) Intent.ACTION_SEND_MULTIPLE else Intent.ACTION_SEND)
    send.type = ShareOut.intentType(args.files.map { it.mime })
    ShareOut.composeText(args.text, args.url)?.let { send.putExtra(Intent.EXTRA_TEXT, it) }
    args.title?.let {
      // EXTRA_TITLE 是选择器预览区的标题，EXTRA_SUBJECT 给邮件之类的目标
      send.putExtra(Intent.EXTRA_TITLE, it)
      send.putExtra(Intent.EXTRA_SUBJECT, it)
    }
    when (uris.size) {
      0 -> {}
      1 -> send.putExtra(Intent.EXTRA_STREAM, uris[0])
      else -> send.putParcelableArrayListExtra(Intent.EXTRA_STREAM, ArrayList(uris))
    }
    if (uris.isNotEmpty()) {
      // ClipData 让选择器能画缩略图，并把读权限一并授给目标
      val clip = ClipData.newRawUri(args.title ?: "", uris[0])
      uris.drop(1).forEach { clip.addItem(ClipData.Item(it)) }
      send.clipData = clip
      send.addFlags(Intent.FLAG_GRANT_READ_URI_PERMISSION)
    }
    val chooser = Intent.createChooser(send, args.title)
    // 不把内容分享回自己（MainActivity 声明了 SEND / SEND_MULTIPLE 的接收入口）
    chooser.putExtra(Intent.EXTRA_EXCLUDE_COMPONENTS, arrayOf<Parcelable>(ComponentName(act, act.javaClass)))
    act.runOnUiThread {
      try {
        act.startActivity(chooser)
        invoke.resolve(JSObject().apply { put("result", "shared") })
      } catch (_: Exception) {
        invoke.reject("unsupported")
      }
    }
  }

  // ---- 分享 ----

  private fun handleIntent(intent: Intent?) {
    if (intent == null) return
    val source = IntakeRules.sourceFor(intent.action) ?: return
    // Activity 重建时 activity.intent 仍是同一个分享，打标记避免重复导入
    if (intent.getBooleanExtra(INTENT_CONSUMED, false)) return
    intent.putExtra(INTENT_CONSUMED, true)
    val app = activity.applicationContext
    Thread {
      val share = try {
        ShareIntake.intake(app, intent)
      } catch (_: Exception) {
        null
      }
      EventLog.log(
        app,
        "share.intent",
        mapOf(
          "source" to source,
          "files" to (share?.getJSONArray("files")?.length() ?: 0),
          "text" to (share?.isNull("text") == false),
          "target" to (share?.has("target") == true),
        ),
      )
      if (share != null) shares.offer(share)
    }.start()
  }

  // ---- inset、系统栏 ----

  /**
   * 真正 edge-to-edge：WebView 铺满整屏（状态栏、刘海与导航栏之下均可见），原生容器只为软键盘加底部 padding；
   * 扣除键盘后的剩余 insets 透传给 WebView（供现代 Chromium 填充 CSS `env(safe-area-inset-*)`），
   * 同时将物理圆角与安全区上报给 Rust / Web 侧兜底（覆盖不支持 systemBars env() 的旧版或定制 WebView）。
   */
  private fun installInsets(act: Activity) {
    val content = act.findViewById<View>(android.R.id.content) ?: return
    ViewCompat.setOnApplyWindowInsetsListener(content) { v, wi ->
      val ime = wi.getInsets(WindowInsetsCompat.Type.ime())
      val density = v.resources.displayMetrics.density
      v.setPadding(0, 0, 0, ime.bottom)
      val base = wi.inset(0, 0, 0, ime.bottom)
      val nav = base.getInsets(WindowInsetsCompat.Type.navigationBars())
      val tappable = base.getInsets(WindowInsetsCompat.Type.tappableElement())
      val clampedNavBottom = ViewportInsets.clampGestureNavBottomPx(
        navBottom = nav.bottom,
        tappableBottom = tappable.bottom,
        density = density,
      )
      // 仅改写 navigationBars 位，避免 setInsets(systemBars(), …) 按位覆写 statusBars / captionBar，
      // 且不裁切 displayCutout 底部挖孔
      val passthrough = if (clampedNavBottom < nav.bottom) {
        WindowInsetsCompat.Builder(base)
          .setInsets(
            WindowInsetsCompat.Type.navigationBars(),
            CoreInsets.of(nav.left, nav.top, nav.right, clampedNavBottom),
          )
          .build()
      } else {
        base
      }
      val safe = passthrough.getInsets(
        WindowInsetsCompat.Type.systemBars() or WindowInsetsCompat.Type.displayCutout(),
      )
      val platform = wi.toWindowInsets()
      val corners = listOf(
        RoundedCorner.POSITION_TOP_LEFT,
        RoundedCorner.POSITION_TOP_RIGHT,
        RoundedCorner.POSITION_BOTTOM_LEFT,
        RoundedCorner.POSITION_BOTTOM_RIGHT,
      ).map { platform?.getRoundedCorner(it)?.radius }
      val next = ViewportInsets.fromWindowInsets(
        density = density,
        safeTop = safe.top,
        safeRight = safe.right,
        safeBottom = safe.bottom,
        safeLeft = safe.left,
        imeBottom = ime.bottom,
        corners = corners,
      )
      if (next != insets) {
        insets = next
        // 同帧内多次 insets 变化（如软键盘动画）合并到下一帧 VSync 再过 JNI 桥发送，padding 仍实时生效。
        pendingInsets = next
        if (!insetsEmitScheduled) {
          insetsEmitScheduled = true
          v.postOnAnimation {
            insetsEmitScheduled = false
            pendingInsets?.let { snap ->
              pendingInsets = null
              emitInsets(snap)
            }
          }
        }
      }
      passthrough
    }
    ViewCompat.requestApplyInsets(content)
  }

  private fun emitInsets(snap: ViewportInsets) {
    val o = snap.toJson()
    EventLog.log(
      activity,
      "insets",
      mapOf(
        "insets" to o.getJSONObject("insets"),
        "safeArea" to o.getJSONObject("safeArea"),
      ),
    )
    o.put("type", "insets")
    trigger("event", o)
  }

  override fun onConfigurationChanged(newConfig: Configuration) {
    // 旋转、折叠展开时 inset 通常会自己重新分发；这里再请求一次兜底
    activity.findViewById<View>(android.R.id.content)?.let { ViewCompat.requestApplyInsets(it) }
  }

  private fun applyChrome(dark: Boolean, color: Int) {
    val act = activity
    act.runOnUiThread {
      val window = act.window
      act.findViewById<View>(android.R.id.content)?.setBackgroundColor(color)
      window.decorView.setBackgroundColor(color)
      // 禁止系统在透明导航栏下方叠半透明对比度遮罩，由网页自身背景延伸铺满
      window.isNavigationBarContrastEnforced = false
      val controller = WindowCompat.getInsetsController(window, window.decorView)
      controller.isAppearanceLightStatusBars = !dark
      controller.isAppearanceLightNavigationBars = !dark
    }
  }

  private fun initialDark(): Boolean =
    activity.resources.configuration.uiMode and Configuration.UI_MODE_NIGHT_MASK == Configuration.UI_MODE_NIGHT_YES

  private fun initialColor(): Int {
    val act = activity
    val id = act.resources.getIdentifier("oryn_bg", "color", act.packageName)
    return if (id != 0) act.getColor(id) else if (initialDark()) Color.BLACK else Color.WHITE
  }
}
