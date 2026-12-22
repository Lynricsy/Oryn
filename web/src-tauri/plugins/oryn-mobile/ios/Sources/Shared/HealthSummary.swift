// 健康数据每日汇总的纯逻辑（M57，docs/plan-m57.md）：睡眠分段归并、上传载荷与取值上限。不引用 HealthKit，
// 由 ci/ios-push-unit 的 HealthSummaryTests 在模拟器上单测；读取 HealthKit 的部分在 HealthReader.swift。
import Foundation

struct HealthSleepOut: Encodable, Equatable {
  /// 入睡与醒来时刻（Unix 毫秒）。
  let start: Int64
  let end: Int64
  /// 各阶段分钟数；来源没有给出阶段时缺省。
  let deep: Double?
  let rem: Double?
  let core: Double?
  let awake: Double?
}

struct HealthWorkoutOut: Encodable, Equatable {
  let type: String
  let start: Int64
  let minutes: Double
  let energyKcal: Double?
  let distanceKm: Double?
}

/// 一天的一个指标，形状同 openapi 的 HealthDayItem。
struct HealthDayOut: Encodable, Equatable {
  let date: String
  let metric: String
  let value: Double
  var min: Double?
  var max: Double?
  var sleep: HealthSleepOut?
  var workouts: [HealthWorkoutOut]?
}

/// 一次上传的载荷，形状同 openapi 的 HealthDaysUpload。
struct HealthUploadOut: Encodable {
  let timezone: String
  let from: String
  let to: String
  let items: [HealthDayOut]
}

/// 一段睡眠样本。`stage` 是 HKCategoryValueSleepAnalysis 的原始值。
struct HealthSleepSegment {
  static let inBed = 0
  static let unspecified = 1
  static let awake = 2
  static let core = 3
  static let deep = 4
  static let rem = 5

  let start: Date
  let end: Date
  let stage: Int
}

enum HealthSummary {
  /// 每日取值上限，与服务端 internal/health 的 Metrics 一致：一个越界的样本不能让整次上传被拒。
  static let limits: [String: Double] = [
    "steps": 200_000, "distance": 500, "activeEnergy": 20_000, "exerciseMinutes": 1_440,
    "heartRate": 300, "restingHeartRate": 300, "hrv": 1_000, "oxygenSaturation": 100,
    "respiratoryRate": 100, "weight": 700, "sleep": 1_440, "workouts": 1_440,
  ]
  static let maxWorkouts = 50
  /// 两段睡眠相隔不到这么久算同一觉。
  static let sessionGap: TimeInterval = 3 * 3600

  static func round2(_ v: Double) -> Double { (v * 100).rounded() / 100 }

  static func millis(_ d: Date) -> Int64 { Int64((d.timeIntervalSince1970 * 1000).rounded()) }

  /// 本地日期 YYYY-MM-DD。固定公历：设备用佛历、和历时年份不能跟着变。
  static func day(_ d: Date, _ tz: TimeZone) -> String {
    var cal = Calendar(identifier: .gregorian)
    cal.timeZone = tz
    let c = cal.dateComponents([.year, .month, .day], from: d)
    return String(format: "%04d-%02d-%02d", c.year ?? 0, c.month ?? 0, c.day ?? 0)
  }

  /// 取值在上限内才上传。
  static func valid(_ item: HealthDayOut) -> Bool {
    guard let limit = limits[item.metric] else { return false }
    return [item.value, item.min ?? 0, item.max ?? 0].allSatisfy { $0.isFinite && $0 >= 0 && $0 <= limit }
  }

  /// 睡眠按「醒来的那一天」归日。几个来源（手表与第三方 App）的样本会重叠：把时间轴切成小段，每段只算一次，
  /// 取最具体的阶段（深睡 > 快速眼动 > 核心 > 未分阶段 > 清醒）。只有「在床上」的不算睡眠。
  /// 一天里有几觉时时长相加，起止时刻取最长的那一觉。
  static func sleep(_ segments: [HealthSleepSegment], from: String, to: String, tz: TimeZone) -> [HealthDayOut] {
    let rank = [
      HealthSleepSegment.deep: 5, HealthSleepSegment.rem: 4, HealthSleepSegment.core: 3,
      HealthSleepSegment.unspecified: 2, HealthSleepSegment.awake: 1,
    ]
    let used = segments.filter { rank[$0.stage] != nil && $0.end > $0.start }
    let asleep = used.filter { $0.stage != HealthSleepSegment.awake }.sorted { $0.start < $1.start }
    var sessions: [(start: Date, end: Date)] = []
    for s in asleep {
      if let last = sessions.last, s.start.timeIntervalSince(last.end) < sessionGap {
        sessions[sessions.count - 1].end = Swift.max(last.end, s.end)
      } else {
        sessions.append((s.start, s.end))
      }
    }

    struct Total {
      var stages: [Int: TimeInterval] = [:]
      var longest: (start: Date, end: Date, asleep: TimeInterval)?
    }
    var days: [String: Total] = [:]
    for session in sessions {
      let inside = used.filter { $0.end > session.start && $0.start < session.end }
      let cuts = Set(
        inside.flatMap {
          [Swift.max($0.start, session.start), Swift.min($0.end, session.end)]
        }
      ).sorted()
      var stages: [Int: TimeInterval] = [:]
      for (a, b) in zip(cuts, cuts.dropFirst()) {
        let covering = inside.filter { $0.start <= a && $0.end >= b }
        if let best = covering.max(by: { rank[$0.stage]! < rank[$1.stage]! }) {
          stages[best.stage, default: 0] += b.timeIntervalSince(a)
        }
      }
      let slept = stages.filter { $0.key != HealthSleepSegment.awake }.values.reduce(0, +)
      let key = day(session.end, tz)
      var total = days[key] ?? Total()
      total.stages.merge(stages, uniquingKeysWith: +)
      if slept > (total.longest?.asleep ?? 0) { total.longest = (session.start, session.end, slept) }
      days[key] = total
    }

    return days.filter { $0.key >= from && $0.key <= to }.sorted { $0.key < $1.key }.compactMap { key, total in
      guard let longest = total.longest else { return nil }
      func minutes(_ stage: Int) -> Double { round2((total.stages[stage] ?? 0) / 60) }
      let slept = total.stages.filter { $0.key != HealthSleepSegment.awake }.values.reduce(0, +)
      let staged = [HealthSleepSegment.deep, HealthSleepSegment.rem, HealthSleepSegment.core]
        .contains { total.stages[$0] != nil }
      return HealthDayOut(
        date: key, metric: "sleep", value: round2(slept / 60),
        sleep: HealthSleepOut(
          start: millis(longest.start), end: millis(longest.end),
          deep: staged ? minutes(HealthSleepSegment.deep) : nil,
          rem: staged ? minutes(HealthSleepSegment.rem) : nil,
          core: staged ? minutes(HealthSleepSegment.core) : nil,
          awake: total.stages[HealthSleepSegment.awake] != nil ? minutes(HealthSleepSegment.awake) : nil))
    }
  }

  /// 运动按开始的那一天归日。
  static func workouts(_ list: [HealthWorkoutOut], from: String, to: String, tz: TimeZone) -> [HealthDayOut] {
    let byDay = Dictionary(grouping: list) { day(Date(timeIntervalSince1970: Double($0.start) / 1000), tz) }
    return byDay.filter { $0.key >= from && $0.key <= to }.sorted { $0.key < $1.key }.map { key, ws in
      let kept = Array(ws.sorted { $0.start < $1.start }.prefix(maxWorkouts))
      let sum = kept.reduce(0) { $0 + $1.minutes }
      return HealthDayOut(date: key, metric: "workouts", value: round2(Swift.min(sum, 1_440)), workouts: kept)
    }
  }
}
