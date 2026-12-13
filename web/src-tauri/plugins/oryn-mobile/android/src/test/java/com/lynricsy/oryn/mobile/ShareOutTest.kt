package com.lynricsy.oryn.mobile

import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test
import java.io.File
import java.nio.file.Files

class ShareOutTest {
  @Test
  fun isUnderOnlyAcceptsFilesInsideRoot() {
    val cache = Files.createTempDirectory("cache").toFile()
    try {
      val root = File(cache, ShareOut.DIR)
      val staged = File(File(root, "0123abcd"), "a.png").apply {
        parentFile!!.mkdirs()
        writeText("x")
      }
      assertTrue(ShareOut.isUnder(root, staged))
      assertFalse(ShareOut.isUnder(root, root))
      assertFalse(ShareOut.isUnder(root, File(cache, "events.jsonl")))
      assertFalse(ShareOut.isUnder(root, File(root, "../events.jsonl")))
      // 前缀相同的兄弟目录不算
      assertFalse(ShareOut.isUnder(root, File(File(cache, "share-out-evil"), "a")))
      assertFalse(ShareOut.isUnder(root, File("/etc/passwd")))
    } finally {
      cache.deleteRecursively()
    }
  }

  @Test
  fun composeTextPutsUrlOnItsOwnLine() {
    assertEquals("看看\nhttps://x/t/1", ShareOut.composeText("看看", "https://x/t/1"))
    assertEquals("https://x/t/1", ShareOut.composeText(null, "https://x/t/1"))
    assertEquals("https://x/t/1", ShareOut.composeText("  ", "https://x/t/1"))
    assertEquals("见 https://x/t/1", ShareOut.composeText("见 https://x/t/1", "https://x/t/1"))
    assertEquals("only", ShareOut.composeText("only", null))
    assertNull(ShareOut.composeText(null, ""))
  }

  @Test
  fun intentTypeTable() {
    assertEquals("text/plain", ShareOut.intentType(emptyList()))
    assertEquals("image/png", ShareOut.intentType(listOf("image/png", "IMAGE/PNG")))
    assertEquals("image/*", ShareOut.intentType(listOf("image/png", "image/jpeg")))
    assertEquals("*/*", ShareOut.intentType(listOf("image/png", "application/pdf")))
    assertEquals("application/octet-stream", ShareOut.intentType(listOf("")))
  }
}
