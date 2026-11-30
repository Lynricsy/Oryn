// 推送探针的 UI 测试（ci/ios-push-check.sh 驱动，只在 CI 的模拟器里跑）：带 ORYN_PUSH_PROBE=1 冷启动 debug 包，
// 探针（PushRegistrar.probe，仅 debug 构建）把 RFC 8291 附录 A 的接收端密钥写进共享钥匙串、请求通知授权并注册远程通知。
// 系统授权框由 SpringBoard 弹出（simctl 不能预先授予通知权限），这里像用户一样点「允许」；没弹框时照常走下去，
// 把 alert=false 交给脚本判定（脚本新建模拟器，第 1 轮必须弹框）。
// 必须弹框的一轮（E2E_ALERT=1）等 120 × waitScale 秒：CI 机器卡顿时框在探针请求授权后 79 秒才出现
// （run 46383737516），另一次 120 秒内没等到（run 46383741724）；其余轮次框不该出现，只等 30 × waitScale 秒。
// 之后两步交给脚本：
//   p-launched  App 在前台：脚本等 AppDelegate 钩子的注册回调日志，simctl push challenge.apns，等 apns.challenge
//   p-done      脚本 simctl terminate 后 push notify.apns，等 NSE 的 nse.* 日志
// 断言全在脚本里（系统日志），测试只负责启动与点授权框。
import XCTest

final class PushE2ETests: E2ECase {

  @MainActor
  func testPushProbe() throws {
    let env = ProcessInfo.processInfo.environment
    guard let log = env["E2E_LOG"] else {
      throw E2EFailure("缺少 TEST_RUNNER_E2E_LOG")
    }
    let app = XCUIApplication(bundleIdentifier: "com.lynricsy.oryn")
    app.launchEnvironment = ["ORYN_PUSH_PROBE": "1", "ORYN_DESKTOP_EVENT_LOG": log]
    app.launch()
    let springboard = XCUIApplication(bundleIdentifier: "com.apple.springboard")

    // 页面语言随模拟器区域，两种文案都认；授权框可能挂在 SpringBoard 或 App 上
    let allow = NSPredicate(format: "label IN %@", ["Allow", "允许"])
    var tapped = false
    let expectAlert = env["E2E_ALERT"] == "1"
    _ = poll(timeout: expectAlert ? 120 : 30) {
      for alert in [springboard.alerts.firstMatch, app.alerts.firstMatch] where alert.exists {
        let button = alert.buttons.matching(allow).firstMatch
        if button.exists && button.isHittable {
          button.tap()
          tapped = true
          return true
        }
      }
      return false
    }
    if expectAlert && !tapped {
      // 诊断（脚本收进制品）：框是没弹，还是弹了没被认出来（不在 alerts 里、按钮文案不同）
      try? springboard.debugDescription.write(
        to: sync.appendingPathComponent("springboard.txt"), atomically: true, encoding: .utf8)
    }
    _ = try checkpoint("p-launched", ["alert": tapped, "appState": app.state.rawValue])
    _ = try checkpoint("p-done")
  }
}
