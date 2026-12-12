// 推送探针的 UI 测试（ci/ios-push-check.sh 驱动，只在 CI 的模拟器里跑）：带 ORYN_PUSH_PROBE=1 冷启动 debug 包，
// 探针（PushRegistrar.probe，仅 debug 构建）把 RFC 8291 附录 A 的接收端密钥写进共享钥匙串、请求通知授权并注册远程通知。
// 系统授权框由 SpringBoard 弹出（simctl 不能预先授予通知权限），这里像用户一样点「允许」；没弹框时照常走下去，
// 把 alert=false 交给脚本判定（脚本新建模拟器，第 1 轮必须弹框）。
// 必须弹框的一轮（E2E_ALERT=1）等 240 × waitScale 秒：CI 机器卡顿时框在探针请求授权后 79 秒才出现
// （run 46383737516），另一次 120 秒内没等到（run 46383741724），还有一次 SpringBoard 8 分钟后才弹框，
// 超过了原来的 120 × 4 秒（PR #39）；其余轮次框不该出现，只等 30 × waitScale 秒。
// 查询授权框时 SpringBoard 或 App 的主线程忙，XCUITest 会取不到快照并报「process main thread busy for 30.0s」
// （run 48877652521）。这种失败记为预期内的失败、当作这次没查到，接着等；其余失败照常记。
// 之后两步交给脚本：
//   p-launched  App 在前台：脚本等 AppDelegate 钩子的注册回调日志，simctl push challenge.apns，等 apns.challenge
//   p-done      脚本 simctl terminate 后 push notify.apns，等 NSE 的 nse.* 日志
// 断言全在脚本里（系统日志），测试只负责启动与点授权框。
import XCTest

final class PushE2ETests: E2ECase {

  @MainActor
  func testPushProbe() throws {
    // 取快照失败不中断测试，由下面的 tolerateBusy 把主线程忙记成预期内的失败
    continueAfterFailure = true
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
    _ = poll(timeout: expectAlert ? 240 : 30) {
      var target: XCUIElement?
      tolerateBusy {
        for alert in [springboard.alerts.firstMatch, app.alerts.firstMatch] where alert.exists {
          let button = alert.buttons.matching(allow).firstMatch
          if button.exists && button.isHittable {
            target = button
            return
          }
        }
      }
      guard let target else { return false }
      // tap 在合成触摸前还会取一次快照找按钮：这一步主线程忙被吞掉时点击没有发生，不算点过，下一次接着找
      tapped = !tolerateBusy { target.tap() }
      return tapped
    }
    if expectAlert && !tapped {
      // 诊断（脚本收进制品）：框是没弹，还是弹了没被认出来（不在 alerts 里、按钮文案不同）
      tolerateBusy {
        try? springboard.debugDescription.write(
          to: sync.appendingPathComponent("springboard.txt"), atomically: true, encoding: .utf8)
      }
    }
    var appState = XCUIApplication.State.unknown
    tolerateBusy { appState = app.state }
    _ = try checkpoint("p-launched", ["alert": tapped, "appState": appState.rawValue])
    _ = try checkpoint("p-done")
  }

  /// 跑一段 XCUITest 查询；其中「主线程忙、取不到快照」的失败记为预期内的失败（非严格：没发生也不算错）。
  /// 返回这段里是否出现过这种失败。
  @MainActor
  @discardableResult
  private func tolerateBusy(_ body: () -> Void) -> Bool {
    var busy = false
    let options = XCTExpectedFailure.Options()
    options.isStrict = false
    options.issueMatcher = { issue in
      guard issue.compactDescription.contains("main thread busy") else { return false }
      busy = true
      return true
    }
    XCTExpectFailure("XCUITest 取快照时主线程忙", options: options, failingBlock: body)
    return busy
  }
}
