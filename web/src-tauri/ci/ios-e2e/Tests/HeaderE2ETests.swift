// 标题菜单往返、网页弹窗让位与真实软键盘；矩形来自原生上报，不比图。
import XCTest

final class HeaderE2ETests: E2ECase {
  private let sidebar = ["Sidebar", "侧边栏"]
  private let rename = ["Rename", "改名"]
  /// 带子菜单的行（mock 线程没有 box，运行环境行点了直接打开信息页，不进子页）
  private let color = ["Color", "颜色"]
  /// 子页返回行的读屏文字是「<common.back>, <父项名>」
  private let back = ["Back, ", "返回, "]

  @MainActor
  func testNativeHeaderEndToEnd() throws {
    let app = try foregroundApp("header")

    // 0. 线程页就绪且原生页头已显示：WebView 之外出现侧栏钮。
    //    冷启动等 300 秒：CI 的 macOS 机器整机卡顿时 WebView 首次加载曾超过 90 秒（脚本那头也等 420 秒）
    try until("300 秒内没有出现原生侧栏钮（线程页没打开，或原生页头没接管）", timeout: 300) {
      try self.native(app, self.sidebar) != nil
    }
    let screen = app.frame.size
    let loaded = try checkpoint("h-loaded")
    guard let lead = rect(loaded["lead"]), let title = rect(loaded["title"]), let trail = rect(loaded["trail"]) else {
      throw E2EFailure("缺少线程页头的按钮矩形：\(loaded)")
    }
    let slots = [lead, title, trail]
    try expectHeader(app, slots, native: true, "接管")

    // 2. 点原生标题胶囊：面板展开
    point(app, title.midX, title.midY).tap()
    try until("点胶囊后原生面板没有展开（没有「改名」行）") { try self.native(app, self.rename) != nil }
    _ = try checkpoint("h-menu")

    // 3. 点「颜色」行：原地换成子页
    try tap(app, color, "颜色行")
    try until("点「颜色」后没有换成子页") {
      let sub = try self.native(app, self.back, prefix: true)
      let main = try self.native(app, self.rename)
      return sub != nil && main == nil
    }

    // 4. 点返回行：回到主页
    try tap(app, back, "返回行", prefix: true)
    try until("点返回后没有回到主页") {
      let main = try self.native(app, self.rename)
      let sub = try self.native(app, self.back, prefix: true)
      return main != nil && sub == nil
    }

    // 5. 点「改名」：菜单收起，网页打开改名对话框，原生页头让位
    try tap(app, rename, "改名行")
    guard app.webViews.textFields.firstMatch.waitForExistence(timeout: 10 * waitScale) else {
      throw E2EFailure("点「改名」后网页没有打开改名对话框（无障碍树里没有输入框）")
    }
    try expectHeader(app, slots, native: false, "对话框打开后")
    _ = try checkpoint("h-dialog")

    // 6. 点对话框上方的遮罩（页头所在的位置，原生已不截触摸）关掉它：原生页头回来
    point(app, screen.width / 2, title.midY).tap()
    try until("点遮罩后改名对话框没有关掉") { !app.webViews.textFields.firstMatch.exists }
    try expectHeader(app, slots, native: true, "对话框关掉后")
    _ = try checkpoint("h-return")

    // 键盘位置和页面偏移由脚本根据焦点前后的视口采样检查。
    let composer = app.webViews.textViews.firstMatch
    guard composer.waitForExistence(timeout: 10 * waitScale) else {
      throw E2EFailure("线程页的无障碍树里没有输入框")
    }
    composer.tap()
    guard app.keyboards.firstMatch.waitForExistence(timeout: 15 * waitScale) else {
      throw E2EFailure("点输入框后 \(Int(15 * waitScale)) 秒内没有弹出软键盘（模拟器连着硬件键盘？）")
    }
    _ = try checkpoint("h-keyboard")
  }
}

@MainActor
extension HeaderE2ETests {
  /// WebView 之外第一个读屏文字匹配的按钮（`prefix` 时按前缀匹配）。
  private func native(_ app: XCUIApplication, _ labels: [String], prefix: Bool = false) throws -> Snap? {
    try allButtons(of: app).native.first { snap in
      labels.contains { prefix ? snap.label.hasPrefix($0) : snap.label == $0 }
    }
  }

  /// 点原生面板里的一行。
  private func tap(_ app: XCUIApplication, _ labels: [String], _ what: String, prefix: Bool = false) throws {
    guard let row = try native(app, labels, prefix: prefix) else {
      throw E2EFailure("原生面板里没有\(what)（\(labels)）")
    }
    point(app, row.frame.midX, row.frame.midY).tap()
  }

  /// 等到原生页头接管（每个矩形里都有原生按钮、没有网页按钮 = 网页三件已 aria-hidden）或让位（矩形里没有原生按钮）。
  private func expectHeader(_ app: XCUIApplication, _ slots: [CGRect], native want: Bool, _ step: String) throws {
    var natives: [[String]] = []
    var webs: [[String]] = []
    let ok = try poll(timeout: 10) {
      natives = []
      webs = []
      let all = try self.allButtons(of: app)
      for slot in slots {
        let b = self.buttons(in: slot, among: all)
        natives.append(b.native.map { $0.label })
        webs.append(b.web.map { $0.label })
      }
      if !want { return natives.allSatisfy { $0.isEmpty } }
      return natives.allSatisfy { !$0.isEmpty } && webs.allSatisfy { $0.isEmpty }
    }
    if !ok {
      throw E2EFailure(
        "\(step)：期望原生页头\(want ? "接管且网页三件隐藏" : "让位")；"
          + "各矩形里的原生按钮 \(natives)，网页按钮 \(webs)")
    }
  }
}
