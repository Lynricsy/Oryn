import ObjectiveC
import UIKit
import UserNotifications
import XCTest

@testable import PushUnitHost

final class PushCallbackTests: XCTestCase {
  // UNNotification 没有公开的请求构造器；用安全归档装入真实请求，不投递系统通知。
  private func notification(nonce: String) throws -> UNNotification {
    let content = UNMutableNotificationContent()
    content.userInfo = ["kind": "gateway_challenge", "challengeId": "challenge-1", "nonce": nonce]
    let request = UNNotificationRequest(identifier: "test", content: content, trigger: nil)
    let archive = NSKeyedArchiver(requiringSecureCoding: true)
    archive.encode(request, forKey: "request")
    archive.encode(Date(), forKey: "date")
    archive.finishEncoding()
    let decoder = try NSKeyedUnarchiver(forReadingFrom: archive.encodedData)
    defer { decoder.finishDecoding() }
    return try XCTUnwrap(UNNotification(coder: decoder))
  }

  func testForegroundOnlyHidesAndForwardsCompleteChallenges() throws {
    let manager = NotificationManager.shared
    var challenges: [[String]] = []
    manager.attachChallenges { challenges.append([$0, $1]) }
    defer { manager.attachChallenges { _, _ in } }

    // 空 nonce 不得触发登记；用本地请求作对照，避免远程通知本就不展示而误过。
    var presentations: [UNNotificationPresentationOptions] = []
    for nonce in ["nonce-1", ""] {
      manager.userNotificationCenter(.current(), willPresent: try notification(nonce: nonce)) {
        presentations.append($0)
      }
    }
    XCTAssertEqual(challenges, [["challenge-1", "nonce-1"]])
    XCTAssertEqual(presentations, [[], [.banner, .list, .sound]])
  }

  // 只截住 UIKit 发往 APNs 的注册请求；由宿主代理走 PushRegistrar 实际安装的两个回调。
  @MainActor
  private func register(deliver: @escaping (UIApplicationDelegate, UIApplication) -> Void) async throws
    -> PushRegistrar.Outcome
  {
    // Swift 也把已废弃的带参数版本导入为同名方法，按无参 Objective-C 选择器取。
    let method = try XCTUnwrap(
      class_getInstanceMethod(UIApplication.self, NSSelectorFromString("registerForRemoteNotifications")))
    let delivered = expectation(description: "宿主代理收到注册回调")
    let intercept: @convention(block) (UIApplication) -> Void = { app in
      if let delegate = app.delegate { deliver(delegate, app) }
      delivered.fulfill()
    }
    let replacement = imp_implementationWithBlock(intercept)
    let original = method_setImplementation(method, replacement)
    defer {
      method_setImplementation(method, original)
      imp_removeBlock(replacement)
    }

    var results: [PushRegistrar.Outcome] = []
    PushRegistrar.shared.register(timeout: 10) { outcome in
      if let outcome { results.append(outcome) }
    }
    await fulfillment(of: [delivered], timeout: 3)
    XCTAssertEqual(results.count, 1)
    return try XCTUnwrap(results.first)
  }

  @MainActor
  func testRegistrationDeliversPaddedLowercaseTokenToWaiterAndObserver() async throws {
    var tokens: [String] = []
    PushRegistrar.shared.observeTokens { tokens.append($0) }
    defer { PushRegistrar.shared.observeTokens { _ in } }

    let result = try await register { delegate, app in
      delegate.application?(app, didRegisterForRemoteNotificationsWithDeviceToken: Data([0x00, 0x0a, 0xbf, 0xff]))
    }
    guard case .token(let token) = result else { return XCTFail("注册成功却没有返回令牌") }
    XCTAssertEqual(token, "000abfff")
    XCTAssertEqual(tokens, ["000abfff"])
  }

  @MainActor
  func testRegistrationFailureReportsSystemErrorWithoutPublishingToken() async throws {
    PushRegistrar.shared.observeTokens { _ in XCTFail("注册失败不应发布令牌") }
    defer { PushRegistrar.shared.observeTokens { _ in } }

    let result = try await register { delegate, app in
      let error = NSError(domain: "APNsTest", code: 42, userInfo: [NSLocalizedDescriptionKey: "注册被拒绝"])
      delegate.application?(app, didFailToRegisterForRemoteNotificationsWithError: error)
    }
    guard case .failed(let detail) = result else { return XCTFail("注册失败却返回了令牌") }
    XCTAssertTrue(detail.contains("APNsTest"))
    XCTAssertTrue(detail.contains("42"))
    XCTAssertTrue(detail.contains("注册被拒绝"))
  }
}
