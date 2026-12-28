// 下载的端到端 UI 测试（ios-e2e-check.sh 驱动，只在 CI 的模拟器里跑）。
// 预览服务在页面上加了一个真的 <a download>（ios-e2e-preview.mjs），文件约 8 秒下完：
// 点链接 → WebKit 转成下载 → 壳写进缓存目录 → 系统分享面板。第一次存到「文件」（途中再点一次，不该开出第二份），第二次关掉面板。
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
    Thread.sleep(forTimeInterval: 2)
    link.tap()
    let save = element(app, ["Save to Files", "存储到“文件”", "存储到文件"])
    guard save.waitForExistence(timeout: 60 * waitScale) else {
      throw E2EFailure("下完没有弹出分享面板：\(app.debugDescription)")
    }
    Thread.sleep(forTimeInterval: 2)
    _ = try checkpoint("download-sheet")
    // 面板铺满屏幕宽度，不是缩在一角的一小条
    let sheet = app.otherElements["ActivityListView"].firstMatch
    guard sheet.exists, sheet.frame.width > app.frame.width * 0.8 else {
      throw E2EFailure("分享面板没有铺满底部：\(sheet.exists ? "\(sheet.frame)" : "找不到面板")\n\(app.debugDescription)")
    }
    // 「存储到“文件”」可能排在这一排的屏幕外：沿着这一排往左滑
    var swipes = 0
    while !(save.isHittable && save.frame.maxX <= app.frame.maxX) && swipes < 5 {
      let from = point(app, app.frame.maxX - 60, save.frame.midY)
      from.press(
        forDuration: 0.05, thenDragTo: from.withOffset(CGVector(dx: -200, dy: 0)),
        withVelocity: .default, thenHoldForDuration: 0.2)
      swipes += 1
    }
    point(app, save.frame.midX, save.frame.midY).tap()
    // 「文件」的存储界面，缺省位置是「我的 iPhone」
    let confirm = app.buttons.matching(NSPredicate(format: "label IN %@", ["Save", "存储"])).firstMatch
    guard confirm.waitForExistence(timeout: 60 * waitScale) else {
      throw E2EFailure("没有出现「文件」的存储界面：\(app.debugDescription)")
    }
    try until("「存储」可点", timeout: 30) { confirm.isEnabled && confirm.isHittable }
    confirm.tap()
    try until("download.share（shared）", timeout: 60) { logHas(log, result: "shared") }

    try until("分享面板收起", timeout: 30) { !sheet.exists && link.isHittable }
    link.tap()
    // 「存储到文件」出现在分享服务的树里，不代表宿主的关闭区域已能接收触摸。
    let dismiss = app.otherElements["PopoverDismissRegion"].firstMatch
    guard poll(timeout: 60, { sheet.exists && save.exists && dismiss.exists && dismiss.isHittable }) else {
      guard sheet.exists && save.exists else {
        throw E2EFailure("第二次下完没有弹出分享面板：\(app.debugDescription)")
      }
      guard dismiss.exists else {
        throw E2EFailure("找不到关闭区域 PopoverDismissRegion：\(app.debugDescription)")
      }
      throw E2EFailure("分享面板的关闭区域不可点：\(app.debugDescription)")
    }
    dismiss.tap()
    // 同一等待预算内，既要有取消回执，也要确认面板和透明宿主不再挡住网页。
    guard poll(timeout: 60, { logHas(log, result: "dismissed") && !sheet.exists && link.isHittable }) else {
      if sheet.exists { throw E2EFailure("点关闭区域后分享面板仍在：\(app.debugDescription)") }
      if !logHas(log, result: "dismissed") { throw E2EFailure("分享面板已收起，但没有 download.share（dismissed）") }
      throw E2EFailure("分享面板已收起，但下载链接仍不可点：\(app.debugDescription)")
    }
    // 留时间让页面收起提示并上报
    Thread.sleep(forTimeInterval: 2)
  }

  @MainActor
  private func element(_ app: XCUIApplication, _ labels: [String]) -> XCUIElement {
    app.descendants(matching: .any).matching(NSPredicate(format: "label IN %@", labels)).firstMatch
  }

  private func logHas(_ path: String, result: String) -> Bool {
    guard let text = try? String(contentsOfFile: path, encoding: .utf8) else { return false }
    return text.split(separator: "\n").contains {
      $0.contains("\"event\":\"download.share\"") && $0.contains("\"result\":\"\(result)\"")
    }
  }
}
