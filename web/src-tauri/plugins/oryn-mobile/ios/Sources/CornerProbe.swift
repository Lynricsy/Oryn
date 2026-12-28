// 屏幕圆角（iOS 26+）：手机上离屏幕边 8 浮着的弹窗要和屏幕的拐角平行，网页得知道四角各有多圆。
// 用系统公开的同心圆角：一个看不见、和 WebView 一样大的视图，圆角设成「跟着容器」，读系统算给它的有效半径——
// iPhone 上是屏幕的圆角，iPad 分屏里是窗口自己的，iPhone Duo 合上时靠铰链的两角比外侧小。
// 直接加在 WebView 里（垫在内容下面，不接触摸），不用等 WebView 挂进父视图。半径变了（转屏、折叠、改窗口大小）系统会让
// 在 layoutSubviews 里读过它的视图重新布局，所以只在那里读；没进窗口时读出来不算数，不上报。
// iOS 26 以下没有这个接口，不上报，网页用自己的缺省圆角。
import Tauri
import UIKit
import WebKit

@available(iOS 26.0, *)
final class CornerProbe: UIView {
  private let onChange: (JSObject) -> Void
  private var last: [CGFloat]?

  init(over webview: WKWebView, onChange: @escaping (JSObject) -> Void) {
    self.onChange = onChange
    super.init(frame: webview.bounds)
    isUserInteractionEnabled = false
    backgroundColor = .clear
    autoresizingMask = [.flexibleWidth, .flexibleHeight]
    cornerConfiguration = .corners(radius: .containerConcentric())
    webview.insertSubview(self, at: 0)
  }

  @available(*, unavailable)
  required init?(coder: NSCoder) { fatalError("init(coder:) 不支持") }

  override func didMoveToWindow() {
    super.didMoveToWindow()
    setNeedsLayout()
  }

  override func layoutSubviews() {
    super.layoutSubviews()
    guard window != nil else { return }
    let radii = [UIRectCorner.topLeft, .topRight, .bottomLeft, .bottomRight].map {
      effectiveRadius(corner: $0)
    }
    guard radii != last else { return }
    last = radii
    let zero: JSObject = ["top": 0, "right": 0, "bottom": 0, "left": 0]
    // 安全区照旧由网页读 env()：这里给 0，网页取两者较大的
    onChange([
      "type": "insets",
      "cornerRadii": [
        "tl": Double(radii[0]), "tr": Double(radii[1]), "bl": Double(radii[2]), "br": Double(radii[3]),
      ] as JSObject,
      "insets": zero, "safeArea": zero,
    ])
  }
}
