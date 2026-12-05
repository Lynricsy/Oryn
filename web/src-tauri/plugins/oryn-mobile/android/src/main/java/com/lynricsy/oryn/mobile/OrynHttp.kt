package com.lynricsy.oryn.mobile

import android.content.Context
import org.json.JSONObject
import java.io.IOException
import java.net.HttpURLConnection
import java.net.URL

/**
 * 推送服务在没有 Rust 时自己发的少量请求（后台登记订阅、FCM 补拉通知、通知上的作答按钮）：Bearer 设备令牌，
 * 不跟随重定向，连接与读取各 15 秒超时（调用方可缩短）。
 * 地址只来自 [PushStore.server]（Rust 登记成功时记下的已配对服务器）。
 */
internal object OrynHttp {
  class Response(val status: Int, val body: String)

  private const val TIMEOUT_MS = 15_000
  private const val MAX_BODY = 1 shl 20

  @Throws(IOException::class)
  fun call(
    context: Context,
    method: String,
    url: String,
    token: String,
    body: JSONObject? = null,
    timeoutMs: Int = TIMEOUT_MS,
  ): Response {
    val conn = URL(url).openConnection() as HttpURLConnection
    var keepAlive = false
    try {
      conn.instanceFollowRedirects = false
      conn.connectTimeout = timeoutMs
      conn.readTimeout = timeoutMs
      conn.requestMethod = method
      conn.setRequestProperty("Authorization", "Bearer $token")
      conn.setRequestProperty("Accept", "application/json")
      conn.setRequestProperty("User-Agent", "Oryn-Android/${version(context)}")
      if (body != null) {
        val bytes = body.toString().toByteArray(Charsets.UTF_8)
        conn.doOutput = true
        conn.setRequestProperty("Content-Type", "application/json")
        conn.setFixedLengthStreamingMode(bytes.size)
        conn.outputStream.use { it.write(bytes) }
      }
      val status = conn.responseCode
      val stream = if (status >= 400) conn.errorStream else conn.inputStream
      var truncated = false
      val text = stream?.use { s ->
        val bytes = s.readNBytes(MAX_BODY)
        // 检查流是否已读到 EOF；未截断时关闭流即可将连接归还 HTTP keep-alive 连接池。
        if (bytes.size == MAX_BODY && s.read() != -1) {
          truncated = true
        }
        String(bytes, Charsets.UTF_8)
      } ?: ""
      keepAlive = !truncated
      return Response(status, text)
    } finally {
      if (!keepAlive) {
        conn.disconnect()
      }
    }
  }

  private fun version(context: Context): String = try {
    context.packageManager.getPackageInfo(context.packageName, 0).versionName ?: ""
  } catch (_: Exception) {
    ""
  }
}
