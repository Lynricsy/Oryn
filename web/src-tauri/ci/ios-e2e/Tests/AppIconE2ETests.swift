// 可替换图标的端到端 UI 测试（ios-e2e-check.sh 驱动，只在 CI 的模拟器里跑）。
// Oryn.app 是 debug 构建：ORYN_E2E_URL 直接打开 mock Web UI 的「设置 → 外观」，走与生产相同的
// open_remote（远程能力 + 宿主命令权限）。测试像用户一样点「品牌色」、点掉系统的「已更改图标」提示，
// 再点回「黑白」：页面 → IPC → host_app_icon_set → Swift → UIApplication.setAlternateIconName → 完成回调 → 应答。
// 壳只在完成回调成功后才写事件日志 appicon.set，所以等到这条事件就证明整条链路（含回调）都走通了；
// 先后顺序由脚本在测试结束后再核对一遍。
import XCTest

final class AppIconE2ETests: E2ECase {

  @MainActor
  func testAlternateIconEndToEnd() throws {
    guard let log = ProcessInfo.processInfo.environment["E2E_LOG"] else {
      throw E2EFailure("缺少 TEST_RUNNER_E2E_LOG")
    }
    let app = try foregroundApp("appicon")
    let springboard = XCUIApplication(bundleIdentifier: "com.apple.springboard")

    // 页面语言随模拟器区域，两种文案都认
    let steps: [(id: String, labels: [String])] = [
      ("accent", ["Brand color", "品牌色"]),
      ("default", ["Mono", "黑白"]),
    ]
    for (index, step) in steps.enumerated() {
      let radio = app.webViews.descendants(matching: .any)
        .matching(NSPredicate(format: "label IN %@", step.labels)).firstMatch
      // 冷启动等 300 秒：CI 的 macOS 机器整机卡顿时 WebView 首次加载曾超过 90 秒
      guard radio.waitForExistence(timeout: index == 0 ? 300 : 30 * waitScale) else {
        throw E2EFailure("设置页没有出现「\(step.labels[0])」（宿主没报出可替换图标，或页面没打开）")
      }
      // 设置页的内容从悬浮页头底下滚过：停在页头那一带的选项 isHittable 仍为真，点下去却落在标题胶囊上。
      // 所以按坐标把它拖到页头与屏幕底边之间再点；拖完停一下，不带惯性。沿右边缘拖，不碰页面里的滑块
      let clear = 140...(app.frame.maxY - 120)
      var drags = 0
      while !(clear.contains(radio.frame.midY) && radio.isHittable) && drags < 12 {
        let dy = max(-280, min(280, app.frame.midY - radio.frame.midY))
        let from = app.coordinate(withNormalizedOffset: CGVector(dx: 0.97, dy: 0.5))
        from.press(
          forDuration: 0.05, thenDragTo: from.withOffset(CGVector(dx: 0, dy: dy)),
          withVelocity: .default, thenHoldForDuration: 0.2)
        drags += 1
      }
      guard clear.contains(radio.frame.midY) else {
        throw E2EFailure("「\(step.labels[0])」滚不到页头下面：\(radio.frame)")
      }
      radio.tap()
      try until("appicon.set（\(step.id)）", timeout: 60) {
        if logHas(log, event: "appicon.set", id: step.id) { return true }
        // 提示可能挂在 App 或 SpringBoard 上。XCTest 的 tap 返回不代表提示已关：
        // 动画期间第一次点击可能落空，提示仍在且按钮可点时才再次点击。
        for alert in [app.alerts.firstMatch, springboard.alerts.firstMatch] {
          let button = alert.buttons.firstMatch
          if button.exists && button.isHittable {
            button.tap()
            break
          }
        }
        return false
      }
    }
  }

  private func logHas(_ path: String, event: String, id: String) -> Bool {
    guard let text = try? String(contentsOfFile: path, encoding: .utf8) else { return false }
    return text.split(separator: "\n").contains { line in
      line.contains("\"event\":\"\(event)\"") && line.contains("\"id\":\"\(id)\"")
    }
  }
}
