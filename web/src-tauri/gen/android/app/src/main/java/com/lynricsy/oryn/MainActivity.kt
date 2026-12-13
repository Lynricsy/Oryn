package com.lynricsy.oryn

import android.graphics.Color
import android.os.Bundle
import android.webkit.WebView
import androidx.activity.SystemBarStyle
import androidx.activity.enableEdgeToEdge
import com.lynricsy.oryn.mobile.OrynMobilePlugin

class MainActivity : TauriActivity() {
  override fun onCreate(savedInstanceState: Bundle?) {
    // 状态栏与导航栏均设为全透明，WebView 铺满整屏（含手势条与三键导航下方）
    enableEdgeToEdge(
      statusBarStyle = SystemBarStyle.auto(Color.TRANSPARENT, Color.TRANSPARENT),
      navigationBarStyle = SystemBarStyle.auto(Color.TRANSPARENT, Color.TRANSPARENT),
    )
    super.onCreate(savedInstanceState)
    OrynMobilePlugin.activityCreated(this, restored = savedInstanceState != null)
  }

  /**
   * wry 每建一个主 WebView 都调这里（含 Activity 因字体大小等未声明的配置变更重建后的那个）。
   * Tauri 只在第一次给插件调 `load`，所以由这里把新的 Activity 与 WebView 交给插件重新绑定。
   */
  override fun onWebViewCreate(webView: WebView) {
    super.onWebViewCreate(webView)
    OrynMobilePlugin.webViewCreated(this, webView)
  }
}
