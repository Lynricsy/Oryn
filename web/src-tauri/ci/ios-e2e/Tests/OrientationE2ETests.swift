// 手机上放大桌面时请系统横屏的端到端 UI 测试（ios-e2e-check.sh 驱动，只在 CI 的模拟器里跑）。
// 手机一直竖着拿：从原生视图菜单打开「桌面」，点「放大」→ 界面横过来；点「竖屏」→ 竖回来但仍铺满；
// 再点「横屏」、「收回」→ 回到竖屏。页面 → IPC → host_orientation_set → Swift → 系统，整条链路都走到。
import XCTest

final class OrientationE2ETests: E2ECase {
  private let desktop = ["Desktop", "桌面"]
  private let enlarge = ["Expand", "放大"]
  private let shrink = ["Exit", "收回"]
  private let upright = ["Upright", "竖屏"]
  private let sideways = ["Rotate", "横屏"]

  @MainActor
  func testDesktopTurnsScreen() throws {
    XCUIDevice.shared.orientation = .portrait
    let app = try foregroundApp("orientation")
    // 冷启动等 300 秒，同其它端到端测试
    try until("原生页头没有出现", timeout: 300) { try self.trail(app) != nil }
    guard let trail = try trail(app) else { return }
    point(app, trail.frame.midX, trail.frame.midY).tap()
    try pick(app, desktop, native: true)
    try pick(app, enlarge, native: false)
    try turned(app, wide: true, "点「放大」")
    _ = try checkpoint("o-land")
    try pick(app, upright, native: false)
    try turned(app, wide: false, "点「竖屏」")
    try pick(app, sideways, native: false)
    try turned(app, wide: true, "点「横屏」")
    try pick(app, shrink, native: false)
    try turned(app, wide: false, "点「收回」")
    _ = try checkpoint("o-back")
  }

  /// 页头最右边的原生钮：视图菜单
  @MainActor
  private func trail(_ app: XCUIApplication) throws -> Snap? {
    let top = try allButtons(of: app).native.filter { $0.frame.minY < 140 && $0.frame.width > 0 }
    return top.count > 1 ? top.max { $0.frame.midX < $1.frame.midX } : nil
  }

  @MainActor
  private func pick(_ app: XCUIApplication, _ labels: [String], native: Bool) throws {
    var hit: Snap?
    try until("没有出现「\(labels[1])」", timeout: 30) {
      let all = try self.allButtons(of: app)
      hit = (native ? all.native : all.web).first { labels.contains($0.label) }
      return hit != nil
    }
    // 转屏动画停下来再点
    Thread.sleep(forTimeInterval: 0.8)
    let all = try allButtons(of: app)
    guard let now = (native ? all.native : all.web).first(where: { labels.contains($0.label) }) ?? hit
    else { return }
    point(app, now.frame.midX, now.frame.midY).tap()
  }

  @MainActor
  private func turned(_ app: XCUIApplication, wide: Bool, _ what: String) throws {
    try until("\(what)后界面没有\(wide ? "横过来" : "竖回来")：\(app.frame)", timeout: 20) {
      (app.frame.width > app.frame.height) == wide
    }
  }
}
