package com.lynricsy.oryn.mobile

import java.io.File
import java.io.IOException

/**
 * 分享出去（M52）：把壳暂存的文件与文本交给系统选择器之前的纯计算（JVM 单测覆盖）。
 * 文件由 Rust 写进 `cacheDir/share-out/<token>/`（`share_sheet.rs`），经 FileProvider 的 `share-out` cache-path 授权给目标应用。
 */
object ShareOut {
  /** 暂存目录名：与 Rust 的 `share_sheet::DIR`、`res/xml/file_paths.xml` 的 cache-path 一致。 */
  const val DIR = "share-out"

  /** [file] 的规范路径是否在 [root] 之下（不含 [root] 本身；`..` 与符号链接按解析后的真实路径判断）。 */
  fun isUnder(root: File, file: File): Boolean = try {
    file.canonicalPath.startsWith(root.canonicalPath + File.separator)
  } catch (_: IOException) {
    false
  }

  /** `EXTRA_TEXT`：文本在前，网址另起一行；文本已含网址时不重复；都没有返回 null。 */
  fun composeText(text: String?, url: String?): String? {
    val t = text?.takeIf { it.isNotBlank() }
    val u = url?.takeIf { it.isNotBlank() }
    return when {
      u == null -> t
      t == null -> u
      t.contains(u) -> t
      else -> "$t\n$u"
    }
  }

  /** 分享 intent 的 MIME：没有文件 `text/plain`；全都相同用它；同一大类用 `大类/*`；否则 `*/*`。 */
  fun intentType(mimes: List<String>): String {
    if (mimes.isEmpty()) return "text/plain"
    val clean = mimes.map { it.lowercase().ifBlank { "application/octet-stream" } }
    val first = clean.first()
    if (clean.all { it == first }) return first
    val major = first.substringBefore('/')
    return if (clean.all { it.substringBefore('/') == major }) "$major/*" else "*/*"
  }
}
