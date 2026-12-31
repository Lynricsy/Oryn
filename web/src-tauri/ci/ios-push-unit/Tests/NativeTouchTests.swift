import UIKit
import WebKit
import XCTest

@testable import PushUnitHost

final class NativeTouchTests: XCTestCase {
  @MainActor
  func testHeaderPassesPageTouchesThroughUnlessMenuIsOpen() {
    let host = HeaderHostView(frame: CGRect(x: 0, y: 0, width: 390, height: 844))
    host.controlFrames = [
      CGRect(x: 12, y: 60, width: 44, height: 44),
      CGRect(x: 68, y: 60, width: 200, height: 44),
    ]
    host.shown = true
    let title = CGPoint(x: 168, y: 82)
    let page = CGPoint(x: 195, y: 422)
    XCTAssertNotNil(host.hitTest(title, with: nil))
    XCTAssertNil(host.hitTest(CGPoint(x: 62, y: 82), with: nil), "两控件之间仍归网页")
    XCTAssertNil(host.hitTest(page, with: nil))

    host.modal = true
    XCTAssertNotNil(host.hitTest(page, with: nil), "点菜单外应收起菜单，不能点穿")
    host.modal = false
    host.passive = true
    XCTAssertNil(host.hitTest(title, with: nil), "侧栏滑出时页头只显示，不接触摸")
    host.passive = false
    host.shown = false
    XCTAssertNil(host.hitTest(title, with: nil), "淡出开始就应放行，不等透明度归零")
  }

  @MainActor
  func testTabBarOnlyCapturesControlsInsideCapsule() {
    let clip = TabBarClipView(frame: CGRect(x: 0, y: 0, width: 320, height: 84))
    clip.touchRect = CGRect(x: 20, y: 0, width: 280, height: 84)
    // 控件比胶囊宽，上下还留有透镜伸展的余量。
    let control = UIControl(frame: CGRect(x: 0, y: 12, width: 320, height: 60))
    clip.addSubview(control)
    XCTAssertIdentical(clip.hitTest(CGPoint(x: 160, y: 42), with: nil), control)
    XCTAssertNil(clip.hitTest(CGPoint(x: 10, y: 42), with: nil), "胶囊外即使有控件也放行")
    XCTAssertNil(clip.hitTest(CGPoint(x: 160, y: 6), with: nil), "裁切层本身不能吞掉空白处的触摸")
  }

  @MainActor
  func testSidebarSnapsByReleasePositionOrFlickDirectionWithoutChangingVerticalTarget() throws {
    guard #available(iOS 26.0, *) else { throw XCTSkip("下沉侧栏需要 iOS 26") }
    let webView = WKWebView(
      frame: CGRect(x: 0, y: 0, width: 390, height: 844), configuration: WKWebViewConfiguration())
    let scroll = webView.scrollView
    scroll.contentInsetAdjustmentBehavior = .never
    scroll.contentInset = UIEdgeInsets(top: 0, left: 10, bottom: 0, right: 20)
    scroll.contentSize = CGSize(width: 690, height: 1200)
    var edge: CGFloat = 0
    let follow = SinkFollow(webview: webView) { edge = $0 }
    defer { follow.remove() }
    let delegate = try XCTUnwrap(scroll.delegate)

    func landing(velocity: CGFloat, projected: CGFloat) -> CGPoint {
      var target = CGPoint(x: projected, y: 240)
      delegate.scrollViewWillEndDragging?(
        scroll, withVelocity: CGPoint(x: velocity, y: 1), targetContentOffset: &target)
      return target
    }

    // 含左右内边距，打开位为 -10，关闭位为 320。慢拖看松手位置，不看预计落点；快甩按方向。
    scroll.contentOffset = CGPoint(x: 150, y: 100)
    XCTAssertEqual(edge, 170, "原生部件应跟随卡片左缘")
    XCTAssertEqual(landing(velocity: 0.1, projected: 165), CGPoint(x: -10, y: 240))
    XCTAssertEqual(landing(velocity: 1, projected: 280), CGPoint(x: 320, y: 240))

    scroll.contentOffset = CGPoint(x: 160, y: 100)
    XCTAssertEqual(landing(velocity: -0.1, projected: 145), CGPoint(x: 320, y: 240))
    XCTAssertEqual(landing(velocity: -1, projected: 30), CGPoint(x: -10, y: 240))
  }
}
