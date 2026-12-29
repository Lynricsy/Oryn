// 下载的端到端 UI 测试（ios-e2e-check.sh 驱动，只在 CI 的模拟器里跑）。
// 分享面板出现时由脚本校验缓存文件；取消后用户应能继续操作网页。
import XCTest

final class DownloadE2ETests: E2ECase {

  @MainActor
  func testDownloadEndToEnd() throws {
    let app = try foregroundApp("download")
    let link = app.webViews.descendants(matching: .any)
      .matching(NSPredicate(format: "label == %@", "e2e-download")).firstMatch
    guard link.waitForExistence(timeout: 180) else { throw E2EFailure("页面上没有出现下载链接") }
    link.tap()
    let sheet = app.otherElements["ActivityListView"].firstMatch
    try until("下载后没有弹出正常宽度的分享面板", timeout: 60) {
      sheet.exists && sheet.frame.width > app.frame.width * 0.8
    }
    _ = try checkpoint("download-sheet")
    let dismiss = app.otherElements["PopoverDismissRegion"].firstMatch
    try until("分享面板不能关闭", timeout: 30) { dismiss.exists && dismiss.isHittable }
    dismiss.tap()
    try until("分享面板未关闭或仍挡住网页", timeout: 60) { !sheet.exists && link.isHittable }
    _ = try checkpoint("download-dismissed")
  }
}
