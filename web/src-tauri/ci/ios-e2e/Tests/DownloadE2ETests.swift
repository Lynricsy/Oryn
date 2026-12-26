// 下载的端到端 UI 测试（ios-e2e-check.sh 驱动，只在 CI 的模拟器里跑）。
// 预览服务在页面上加了一个真的 <a download>（ios-e2e-preview.mjs），文件约 8 秒下完：
// 点链接 → WebKit 转成下载 → 壳写进缓存目录 → 系统分享面板。第一次存到「文件」，第二次关掉面板。
// 文件内容、提示文字与缓存清理由脚本在测试结束后核对。
import XCTest

final class DownloadE2ETests: E2ECase {

  @MainActor
  func testDownloadEndToEnd() throws {
    guard let log = ProcessInfo.processInfo.environment["E2E_LOG"] else {
      throw E2EFailure("缺少 TEST_RUNNER_E2E_LOG")
    }
    let app = try foregroundApp("download")
    let link = app.webViews.descendants(matching: .any)
      .matching(NSPredicate(format: "label == %@", "e2e-download")).firstMatch
    // 冷启动等 300 秒，同可替换图标的测试
    guard link.waitForExistence(timeout: 300) else { throw E2EFailure("页面上没有出现下载链接") }

    link.tap()
    let save = element(app, ["Save to Files", "存储到“文件”", "存储到文件"])
    guard save.waitForExistence(timeout: 60 * waitScale) else {
      throw E2EFailure("下完没有弹出分享面板：\(app.debugDescription)")
    }
    _ = try checkpoint("download-sheet")
    save.tap()
    // 「文件」的存储界面，缺省位置是「我的 iPhone」
    let confirm = app.buttons.matching(NSPredicate(format: "label IN %@", ["Save", "存储"])).firstMatch
    guard confirm.waitForExistence(timeout: 60 * waitScale) else {
      throw E2EFailure("没有出现「文件」的存储界面：\(app.debugDescription)")
    }
    try until("「存储」可点", timeout: 30) { confirm.isEnabled && confirm.isHittable }
    confirm.tap()
    try until("download.share（shared）", timeout: 60) { logHas(log, result: "shared") }

    try until("分享面板收起", timeout: 30) { link.isHittable }
    link.tap()
    guard save.waitForExistence(timeout: 60 * waitScale) else {
      throw E2EFailure("第二次下完没有弹出分享面板：\(app.debugDescription)")
    }
    let close = element(app, ["Close", "关闭"], in: app.otherElements["ActivityListView"])
    guard close.waitForExistence(timeout: 30 * waitScale) else {
      throw E2EFailure("分享面板上没有关闭按钮：\(app.debugDescription)")
    }
    close.tap()
    try until("download.share（dismissed）", timeout: 60) { logHas(log, result: "dismissed") }
    // 留时间让页面收起提示并上报
    Thread.sleep(forTimeInterval: 2)
  }

  @MainActor
  private func element(_ app: XCUIApplication, _ labels: [String], in root: XCUIElement? = nil) -> XCUIElement {
    (root ?? app).descendants(matching: .any).matching(NSPredicate(format: "label IN %@", labels)).firstMatch
  }

  private func logHas(_ path: String, result: String) -> Bool {
    guard let text = try? String(contentsOfFile: path, encoding: .utf8) else { return false }
    return text.split(separator: "\n").contains {
      $0.contains("\"event\":\"download.share\"") && $0.contains("\"result\":\"\(result)\"")
    }
  }
}
