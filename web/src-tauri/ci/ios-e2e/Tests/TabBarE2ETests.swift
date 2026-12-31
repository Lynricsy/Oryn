// 用真实触摸确认原生按钮接管、分区选择回传和收起，网页回退不能冒充成功。
import XCTest

final class TabBarE2ETests: E2ECase {

  // XCUITest 的 API 都在主 actor 上（同 Xcode 16+ 的 UI 测试模板）
  @MainActor
  func testNativeTabBarEndToEnd() throws {
    let app = try foregroundApp("e2e")

    // 0. 远程页面就绪：侧栏钮出现（网页钮，或原生页头接管后的原生钮；compact 下沉侧栏布局）
    let toggle = app.buttons
      .matching(NSPredicate(format: "label IN %@", ["Sidebar", "侧边栏"])).firstMatch
    // 开合的判据：侧栏自己的「收起侧边栏」按钮（侧栏关着时 inert，不在无障碍树里）
    let collapse = app.webViews.buttons
      .matching(NSPredicate(format: "label IN %@", ["Collapse sidebar", "收起侧边栏"])).firstMatch
    // 冷启动等 300 秒：CI 的 macOS 机器整机卡顿时 WebView 首次加载曾超过 90 秒
    guard toggle.waitForExistence(timeout: 300) else {
      throw E2EFailure("300 秒内没有出现侧栏钮（远程页面没打开，或没进 compact 布局）")
    }
    let screen = app.frame.size
    let loaded = try checkpoint("loaded")
    guard let capsule = rect(loaded["frame"]) else {
      throw E2EFailure("脚本没有回传胶囊矩形：\(loaded)")
    }
    // 侧栏宽 = 胶囊左右各让出 12（SectionTabBar 的 px-3）= 根滚动的可滚范围。脚本已确认 sink 接管、原生侧栏钮显示，
    // 并停稳在关闭位，此刻侧栏钮的左缘就是之后每次收起要回到的位置
    let sink = Sink(
      toggle: toggle, collapse: collapse, capsule: capsule, width: capsule.minX * 2 + capsule.width,
      home: toggle.frame.minX)

    sink.toggle.tap()
    let items = try expectSink(app, sink, open: true, "打开")
    _ = try checkpoint("open")
    let projects = items[2]
    point(app, projects.frame.midX, projects.frame.midY).tap()
    try until("点「项目」后原生选中项变成第 3 项") {
      let now = try self.buttons(in: capsule, of: app).native
      return now.count == 4 && now[2].selected
    }
    _ = try expectSink(app, sink, open: true, "点「项目」后")
    _ = try checkpoint("projects")

    point(app, screen.width - 16, screen.height / 2).tap()
    _ = try expectSink(app, sink, open: false, "关闭")
    _ = try checkpoint("closed")
  }
}

/// 下沉侧栏的几何：侧栏钮（首页由原生页头接管）、侧栏的「收起侧边栏」按钮、原生底栏胶囊、侧栏宽（= 打开位的卡片平移）、
/// 关闭位时侧栏钮的左缘。
private struct Sink {
  let toggle: XCUIElement
  let collapse: XCUIElement
  let capsule: CGRect
  let width: CGFloat
  let home: CGFloat
}

@MainActor
extension TabBarE2ETests {
  /// 露出的卡片条（SinkLayout 的 sink-close，铺满卡片）的读屏文字（common.close）。
  private var close: [String] { ["Close", "关闭"] }

  /// 等下沉侧栏开 / 合到位，返回最后一次看到的原生按钮（关上时为空）。卡片位置是根滚动，网页元素与原生侧栏钮的无障碍矩形随之平移：
  /// 打开：侧栏的「收起侧边栏」进入无障碍树（网页在根滚动停稳后才提交开合，侧栏这时才去掉 inert，所以它一出现卡片就已静止），
  /// 卡片条左缘在侧栏宽处（±1pt），胶囊矩形里是 UITabBar 的 4 个按钮，且网页里没有同名按钮（网页胶囊已 aria-hidden）。
  /// 关上：「收起侧边栏」退出无障碍树（侧栏 inert），侧栏钮左缘回到起始位置（±1pt；原生钮随根滚动平移，要等平移走完）。
  /// 裁到宽 0 的 UITabBar 关着时也在树里，所以关上不看原生按钮。轮询而不是固定等待。
  private func expectSink(
    _ app: XCUIApplication, _ sink: Sink, open: Bool, _ step: String
  ) throws -> [Snap] {
    var last: (native: [Snap], web: [Snap]) = ([], [])
    var shown = false
    var edge: CGFloat?
    let ok = try poll(timeout: 20) {
      shown = sink.collapse.exists
      if !open {
        edge = shown || !sink.toggle.exists ? nil : sink.toggle.frame.minX
        guard let x = edge else { return false }
        return abs(x - sink.home) <= 1
      }
      let all = try self.allButtons(of: app)
      last = self.buttons(in: sink.capsule, among: all)
      // 同名按钮可能不止一个（侧栏里也可能有「关闭」）：取左缘离侧栏宽最近的那个
      edge = all.web.filter { self.close.contains($0.label) }.map(\.frame.minX)
        .min { abs($0 - sink.width) < abs($1 - sink.width) }
      guard shown, let x = edge, abs(x - sink.width) <= 1 else { return false }
      let labels = Set(last.native.map(\.label))
      return last.native.count == 4 && !last.web.contains { labels.contains($0.label) }
    }
    if !ok {
      let seen = edge.map { "\($0)" } ?? "没有"
      throw E2EFailure(
        "\(step)：期望侧栏"
          + (open
            ? "打开（侧栏可交互、卡片条左缘 \(sink.width)、原生底栏 4 项、网页胶囊隐藏）；卡片条左缘 \(seen)，"
            : "收起（侧栏 inert、侧栏钮回到左缘 \(sink.home)）；侧栏钮左缘 \(seen)，")
          + "「收起侧边栏」\(shown ? "在" : "不在")无障碍树里，"
          + "原生按钮 \(last.native.map(\.label))，网页按钮 \(last.web.map(\.label))")
    }
    return open ? last.native : []
  }
}
