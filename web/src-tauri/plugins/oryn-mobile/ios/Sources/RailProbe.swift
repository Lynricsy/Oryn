// iPhone Duo 竖栏（iOS 27.1+）：合上时的外屏、展开后横放的内屏上，系统把状态栏、相机与工具栏、标签栏竖排在一侧
// （HIG「Designing for iPhone Duo → Vertical controls」）。Oryn 的页头与底栏是自己画的，系统不会替它们竖排，只把那一条当安全区
// 空着；内屏横放时还把竖排的状态栏算成整条顶边的安全区，内容顶上空出一大条、右上角又被状态栏压住。
// 这里读系统给的竖栏一侧（traitCollection.verticalBarEdge）与该侧的 bar 布局指引（layoutGuide(for: .bar(onEdge:extent:))），
// 算出 Oryn 竖栏的矩形（以相机为中线、顶端让开状态栏与相机）与竖栏之外内容区的安全区：左右取横向收角的安全区并上竖栏那一列；
// 顶边只让开横向落在内容区里的遮挡区（横向收角指引在内屏横放时仍让出整条顶边，见 report()）。矩形直接交给原生竖栏
// （onFrame → RailOverlay）；矩形与安全区另经
// trigger("event", {type: "rail", side?, frame?, safeArea, probe}) 交给 Rust → 网页（lib/rail.ts：内容让出竖栏那一列）。
// 装在 WebView 的父视图上、与之同大、透明且不接触摸：折叠 / 展开 / 转屏会改它的边界、安全区或 trait，任一变化重算，结果变了才上报。
// 重算只在几何真的变了时排（边界尺寸、安全区、竖栏一侧、是否在窗口里，见 Key），而且不在布局回调里同步做：读 bar 指引、
// reservedRegions 可能让 UIKit 再排布局，在 layoutSubviews 里每次都重算（同步，或每次排一个主队列任务）就可能自己喂自己；
// CI 上换成每次排主队列任务那一版后 App 启动页都出不来（疑似主线程被占满）。指引可能晚一轮才解出来，所以 Key 变了之后
// 隔 0.05 秒与 0.5 秒各算一次，结果没变不上报。
// probe 是原始量测（系统安全区、收角安全区、两侧 bar 指引、遮挡区、状态栏），只进事件日志，供 CI 在 Duo 模拟器上核对。
import Tauri
import UIKit
import WebKit

@available(iOS 27.1, *)
final class RailProbe: UIView {
  /// 竖栏宽（pt）：44pt 的圆钮两侧各留 10pt。
  static let extent: CGFloat = 64

  private struct State: Equatable {
    let bounds: CGRect
    let side: String?
    let rail: CGRect?
    let safe: UIEdgeInsets
  }

  private weak var webview: WKWebView?
  private let onChange: (JSObject) -> Void
  /// 竖栏矩形（WebView 坐标，不竖排时为 nil）直接交给原生竖栏（RailOverlay），不绕网页。
  private let onFrame: (CGRect?) -> Void
  private lazy var leadingBar = layoutGuide(for: .bar(onEdge: .leading, extent: Self.extent))
  private lazy var trailingBar = layoutGuide(for: .bar(onEdge: .trailing, extent: Self.extent))
  private lazy var cornerSafe = layoutGuide(for: .safeArea(cornerAdaptation: .horizontal))
  private var last: State?
  /// 触发重算的几何：与上次相同就不排（布局回调本身不算变化）
  private struct Key: Equatable {
    let size: CGSize
    let safe: UIEdgeInsets
    let edge: Int
    let attached: Bool
  }
  private var lastKey: Key?

  init(
    webview: WKWebView, onChange: @escaping (JSObject) -> Void,
    onFrame: @escaping (CGRect?) -> Void
  ) {
    self.webview = webview
    self.onChange = onChange
    self.onFrame = onFrame
    super.init(frame: .zero)
    isUserInteractionEnabled = false
    backgroundColor = .clear
    autoresizingMask = [.flexibleWidth, .flexibleHeight]
    // 布局指引先建好：第一轮布局就能求解出它们的 layoutFrame
    _ = (leadingBar, trailingBar, cornerSafe)
    // 折叠 / 展开 / 转屏都会改边界或安全区；尺寸类变化另外再看一次（竖栏的一侧随之变）
    registerForTraitChanges([UITraitHorizontalSizeClass.self, UITraitVerticalSizeClass.self]) {
      (probe: RailProbe, _: UITraitCollection) in
      probe.geometryMaybeChanged()
    }
  }

  @available(*, unavailable)
  required init?(coder: NSCoder) {
    fatalError("init(coder:) has not been implemented")
  }

  override func didMoveToWindow() {
    super.didMoveToWindow()
    geometryMaybeChanged()
  }

  override func safeAreaInsetsDidChange() {
    super.safeAreaInsetsDidChange()
    geometryMaybeChanged()
  }

  override func layoutSubviews() {
    super.layoutSubviews()
    geometryMaybeChanged()
  }

  private func geometryMaybeChanged() {
    let key = Key(
      size: bounds.size, safe: safeAreaInsets, edge: traitCollection.verticalBarEdge.rawValue,
      attached: window != nil)
    guard key != lastKey else { return }
    lastKey = key
    for delay in [0.05, 0.5] {
      DispatchQueue.main.asyncAfter(deadline: .now() + delay) { [weak self] in self?.report() }
    }
  }

  private func report() {
    guard let webview, bounds.width > 0, bounds.height > 0 else { return }
    let web = webview.bounds
    let toWeb = { (r: CGRect) in self.convert(r, to: webview) }
    let edge = traitCollection.verticalBarEdge
    let bar: CGRect?
    switch edge {
    case .leading: bar = toWeb(leadingBar.layoutFrame)
    case .trailing: bar = toWeb(trailingBar.layoutFrame)
    default: bar = nil
    }
    let occlusions = reservedRegions(kind: .occlusion).map { toWeb($0.frame) }
    // statusBarFrame 是场景坐标（UIKit 文档）：按场景的坐标空间换到 WebView
    var statusBar: CGRect?
    if let scene = window?.windowScene, let manager = scene.statusBarManager {
      statusBar = webview.convert(manager.statusBarFrame, from: scene.coordinateSpace)
    }
    let corner = toWeb(cornerSafe.layoutFrame)

    // 内容区的安全区：优先取横向收角的安全区指引，没求解出来（空矩形）时退回系统安全区
    var safe =
      corner.width > 0 && corner.height > 0
      ? UIEdgeInsets(
        top: corner.minY - web.minY, left: corner.minX - web.minX,
        bottom: web.maxY - corner.maxY, right: web.maxX - corner.maxX)
      : webview.safeAreaInsets
    var side: String?
    var rail: CGRect?
    if let bar, bar.width > 0, bar.height > 0 {
      // 竖栏以相机为中线（系统竖排的状态栏也以它为轴；bar 指引的中线与相机差几 pt），没有相机时取指引的中线；
      // 顶端让开同一列里的状态栏与遮挡区（相机、灵动岛）
      let column = CGRect(x: bar.minX, y: web.minY, width: bar.width, height: web.height)
      let camera = occlusions.filter { $0.intersects(column) }
      let mid = camera.first?.midX ?? bar.midX
      let x = min(max(mid - bar.width / 2, web.minX), web.maxX - bar.width)
      let blockers = camera + [statusBar].compactMap { $0 }.filter { $0.intersects(column) }
      let top = blockers.map(\.maxY).reduce(bar.minY) { max($0, $1) }
      rail = CGRect(x: x, y: top, width: bar.width, height: max(0, bar.maxY - top))
      // 内容区让到竖栏与指引两者靠里的那条边
      if bar.midX > web.midX {
        side = "right"
        safe.right = max(safe.right, web.maxX - min(bar.minX, x))
      } else {
        side = "left"
        safe.left = max(safe.left, max(bar.maxX, x + bar.width) - web.minX)
      }
      // 状态栏与相机已在竖栏这一列里。内屏横放时系统安全区与横向收角指引仍按竖排状态栏的高度让出整条顶边（实测 82pt，
      // 遮挡区只有右上角 84×124 的状态栏那一块，全在竖栏这一列），内容顶上空一大条。顶边改为只让开横向落在内容区里的
      // 遮挡区：HIG「Reserved regions」里内屏相机只在启用时才是遮挡区，那时把顶边推下来；外屏系统给的顶边本来就是 0
      let lo = web.minX + safe.left
      let hi = web.maxX - safe.right
      safe.top = occlusions.filter { $0.maxX > lo && $0.minX < hi }.map { $0.maxY - web.minY }.max() ?? 0
    }
    safe = UIEdgeInsets(
      top: max(0, safe.top), left: max(0, safe.left), bottom: max(0, safe.bottom),
      right: max(0, safe.right))

    let state = State(bounds: web, side: side, rail: rail, safe: safe)
    guard state != last else { return }
    if state.rail != last?.rail { onFrame(rail) }
    last = state

    var probe: JSObject = [
      "edge": edge.rawValue,
      "bounds": Self.json(web),
      "safeArea": Self.json(webview.safeAreaInsets),
      "cornerSafe": Self.json(corner),
      "leadingBar": Self.json(toWeb(leadingBar.layoutFrame)),
      "trailingBar": Self.json(toWeb(trailingBar.layoutFrame)),
      "occlusions": occlusions.map { Self.json($0) as JSValue } as JSArray,
    ]
    if let statusBar { probe["statusBar"] = Self.json(statusBar) }
    var data: JSObject = ["type": "rail", "safeArea": Self.json(safe), "probe": probe]
    if let side, let rail {
      data["side"] = side
      data["frame"] = Self.json(rail)
    }
    onChange(data)
  }

  private static func json(_ r: CGRect) -> JSObject {
    ["x": Double(r.minX), "y": Double(r.minY), "width": Double(r.width), "height": Double(r.height)]
  }

  private static func json(_ i: UIEdgeInsets) -> JSObject {
    ["top": Double(i.top), "right": Double(i.right), "bottom": Double(i.bottom), "left": Double(i.left)]
  }
}
