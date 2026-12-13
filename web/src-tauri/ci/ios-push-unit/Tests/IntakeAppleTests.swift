// 分享进来（M52 S3）只在 Apple 平台上能测的部分（ci/ios-push-unit.sh 在模拟器上跑）：
// - 扩展按壳的 Rust（security-framework 的 set_generic_password：service com.lynricsy.oryn、account = 服务器 origin、不指定访问组）
//   写下的钥匙串项读回设备令牌；
// - 分享建议行的群组图像按要求的边长（≥ 360 px）绘制。
import Security
import UIKit
import XCTest

@testable import PushUnitHost

final class IntakeAppleTests: XCTestCase {
  private let server = "https://oryn-intake-test.example"

  private func rustItem() -> [String: Any] {
    [
      kSecClass as String: kSecClassGenericPassword,
      kSecAttrService as String: IntakeToken.service,
      kSecAttrAccount as String: server,
    ]
  }

  override func tearDown() {
    SecItemDelete(rustItem() as CFDictionary)
    super.tearDown()
  }

  func testTokenReadsShellKeychainItem() {
    SecItemDelete(rustItem() as CFDictionary)
    XCTAssertNil(IntakeToken.read(server: server))
    var add = rustItem()
    add[kSecValueData as String] = Data("odt_test_token".utf8)
    XCTAssertEqual(SecItemAdd(add as CFDictionary, nil), errSecSuccess)
    XCTAssertEqual(IntakeToken.read(server: server), "odt_test_token")
    XCTAssertNil(IntakeToken.read(server: server + ":1"), "account 必须与服务器 origin 逐字相同")
  }

  func testSuggestionAvatarSize() throws {
    for avatar in [
      NotifyAvatarArgs(kind: "thread", icon: "★", color: "blue", image: nil, hash: nil),
      NotifyAvatarArgs(kind: "assistant", icon: nil, color: nil, image: nil, hash: nil),
    ] {
      let png = try XCTUnwrap(NotificationAvatarRenderer.renderPNG(avatar, px: 384))
      let image = try XCTUnwrap(UIImage(data: png))
      XCTAssertEqual(image.size.width * image.scale, 384)
      XCTAssertEqual(image.size.height * image.scale, 384)
    }
    let small = try XCTUnwrap(
      NotificationAvatarRenderer.renderPNG(NotifyAvatarArgs(kind: "system", icon: nil, color: nil, image: nil, hash: nil)))
    XCTAssertEqual(try XCTUnwrap(UIImage(data: small)).size.width, NotificationAvatarRenderer.defaultPx)
  }
}
