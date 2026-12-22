// 健康数据每日汇总的单元测试（plugins/oryn-mobile/ios/Sources/Shared/HealthSummary.swift；ci/ios-push-unit.sh 驱动）。
import XCTest

@testable import PushUnitHost

final class HealthSummaryTests: XCTestCase {
  private let tz = TimeZone(identifier: "Asia/Shanghai")!

  private func at(_ s: String) -> Date {
    let f = DateFormatter()
    f.locale = Locale(identifier: "en_US_POSIX")
    f.timeZone = tz
    f.dateFormat = "yyyy-MM-dd HH:mm"
    return f.date(from: s)!
  }

  private func seg(_ a: String, _ b: String, _ stage: Int) -> HealthSleepSegment {
    HealthSleepSegment(start: at(a), end: at(b), stage: stage)
  }

  private func sleep(_ s: [HealthSleepSegment]) -> [HealthDayOut] {
    HealthSummary.sleep(s, from: "2026-12-20", to: "2026-12-22", tz: tz)
  }

  /// 跨午夜的一觉归到醒来的那天；中途清醒不计入睡眠时长。
  func testNightBelongsToWakeDay() {
    let out = sleep([
      seg("2026-12-20 23:00", "2026-12-21 01:00", HealthSleepSegment.core),
      seg("2026-12-21 01:00", "2026-12-21 01:20", HealthSleepSegment.awake),
      seg("2026-12-21 01:20", "2026-12-21 02:20", HealthSleepSegment.deep),
      seg("2026-12-21 02:20", "2026-12-21 03:00", HealthSleepSegment.rem),
    ])
    XCTAssertEqual(out.count, 1)
    XCTAssertEqual(out[0].date, "2026-12-21")
    XCTAssertEqual(out[0].value, 220)
    XCTAssertEqual(
      out[0].sleep,
      HealthSleepOut(
        start: HealthSummary.millis(at("2026-12-20 23:00")), end: HealthSummary.millis(at("2026-12-21 03:00")),
        deep: 60, rem: 40, core: 120, awake: 20))
  }

  /// 手表与第三方 App 记了同一晚：重叠的时间只算一次，取有阶段的那份；「在床上」不算睡眠。
  func testOverlappingSourcesCountOnce() {
    let out = sleep([
      seg("2026-12-20 22:30", "2026-12-21 07:30", HealthSleepSegment.inBed),
      seg("2026-12-20 23:00", "2026-12-21 07:00", HealthSleepSegment.unspecified),
      seg("2026-12-20 23:00", "2026-12-21 05:00", HealthSleepSegment.core),
      seg("2026-12-21 05:00", "2026-12-21 07:00", HealthSleepSegment.deep),
    ])
    XCTAssertEqual(out.map(\.value), [480])
    XCTAssertEqual(out[0].sleep?.core, 360)
    XCTAssertEqual(out[0].sleep?.deep, 120)
  }

  /// 没有阶段的来源：不把阶段写成 0。
  func testUnstagedSleepHasNoStages() {
    let out = sleep([seg("2026-12-21 00:00", "2026-12-21 06:00", HealthSleepSegment.unspecified)])
    XCTAssertEqual(out.map(\.value), [360])
    XCTAssertNil(out[0].sleep?.deep)
    XCTAssertNil(out[0].sleep?.awake)
  }

  /// 午睡与夜里的睡眠相加，起止取最长的一觉；只有「在床上」时没有这一天；范围外的日子不出现。
  func testNapsAndRange() {
    let out = sleep([
      seg("2026-12-21 00:00", "2026-12-21 07:00", HealthSleepSegment.unspecified),
      seg("2026-12-21 13:00", "2026-12-21 13:30", HealthSleepSegment.unspecified),
      seg("2026-12-21 23:00", "2026-12-22 07:00", HealthSleepSegment.inBed),
      seg("2026-12-19 00:00", "2026-12-19 07:00", HealthSleepSegment.unspecified),
    ])
    XCTAssertEqual(out.map(\.date), ["2026-12-21"])
    XCTAssertEqual(out[0].value, 450)
    XCTAssertEqual(out[0].sleep?.end, HealthSummary.millis(at("2026-12-21 07:00")))
  }

  /// 日期按给定时区的公历算。
  func testDayUsesTimeZone() {
    let late = at("2026-12-21 23:30")
    XCTAssertEqual(HealthSummary.day(late, tz), "2026-12-21")
    XCTAssertEqual(HealthSummary.day(late, TimeZone(identifier: "Pacific/Auckland")!), "2026-12-22")
  }

  func testWorkoutsGroupByStartDay() {
    func w(_ s: String, _ m: Double) -> HealthWorkoutOut {
      HealthWorkoutOut(type: "running", start: HealthSummary.millis(at(s)), minutes: m, energyKcal: nil, distanceKm: nil)
    }
    let out = HealthSummary.workouts(
      [w("2026-12-21 23:50", 30), w("2026-12-21 08:00", 20), w("2026-12-10 08:00", 20)],
      from: "2026-12-20", to: "2026-12-22", tz: tz)
    XCTAssertEqual(out.map(\.date), ["2026-12-21"])
    XCTAssertEqual(out[0].value, 50)
    XCTAssertEqual(out[0].workouts?.map(\.minutes), [20, 30])
  }

  /// 越界的值单独丢弃，不拖累整次上传。
  func testValid() {
    func item(_ metric: String, _ v: Double) -> HealthDayOut { HealthDayOut(date: "2026-12-21", metric: metric, value: v) }
    XCTAssertTrue(HealthSummary.valid(item("oxygenSaturation", 97)))
    XCTAssertFalse(HealthSummary.valid(item("oxygenSaturation", 9700)))
    XCTAssertFalse(HealthSummary.valid(item("steps", -1)))
    XCTAssertFalse(HealthSummary.valid(item("steps", .nan)))
    XCTAssertFalse(HealthSummary.valid(item("unknown", 1)))
  }
}
