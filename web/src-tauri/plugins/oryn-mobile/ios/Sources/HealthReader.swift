// HealthKit 的只读接入（M57，docs/plan-m57.md）：授权、按天汇总、后台投递。上传由 Rust 做（src/health.rs），这里不碰网络。
// - enable：弹系统授权页（只读），之后开后台投递并记下是为哪台服务器开的；disable 反之。
// - read：最近 `days` 天的每日汇总。任一查询出错（锁屏时数据库不可读、还没授权）就整次失败，由调用方放弃这次上传：
//   把读取失败当成「没有数据」会让服务器删掉已有的数据。
// - 观察者：数据变化或启动时经 onChange 通知一次（2 秒内的合并），Rust 同步完调 done，才向 HealthKit 应答
//   （不应答会被退避，三次后停止投递）；25 秒还没等到 done 也先应答，免得后台时限用完被系统终止。
// HealthKit 不告诉 App 读取被拒绝：被拒绝与没有数据都是空结果。
import Foundation
import HealthKit
import UIKit

final class HealthReader {
  static let shared = HealthReader()

  enum Failure: String, Error {
    case unsupported, locked
    case notDetermined = "not_determined"
    case failed
  }

  private struct Quantity {
    let metric: String
    let id: HKQuantityTypeIdentifier
    let unit: HKUnit
    let options: HKStatisticsOptions
    var scale = 1.0
  }

  private static let quantities: [Quantity] = {
    let perMinute = HKUnit.count().unitDivided(by: .minute())
    let range: HKStatisticsOptions = [.discreteAverage, .discreteMin, .discreteMax]
    return [
      Quantity(metric: "steps", id: .stepCount, unit: .count(), options: .cumulativeSum),
      Quantity(metric: "distance", id: .distanceWalkingRunning, unit: .meterUnit(with: .kilo), options: .cumulativeSum),
      Quantity(metric: "activeEnergy", id: .activeEnergyBurned, unit: .kilocalorie(), options: .cumulativeSum),
      Quantity(metric: "exerciseMinutes", id: .appleExerciseTime, unit: .minute(), options: .cumulativeSum),
      Quantity(metric: "heartRate", id: .heartRate, unit: perMinute, options: range),
      Quantity(metric: "restingHeartRate", id: .restingHeartRate, unit: perMinute, options: .discreteAverage),
      Quantity(metric: "hrv", id: .heartRateVariabilitySDNN, unit: .secondUnit(with: .milli), options: .discreteAverage),
      Quantity(metric: "oxygenSaturation", id: .oxygenSaturation, unit: .percent(), options: range, scale: 100),
      Quantity(metric: "respiratoryRate", id: .respiratoryRate, unit: perMinute, options: .discreteAverage),
      Quantity(metric: "weight", id: .bodyMass, unit: .gramUnit(with: .kilo), options: .mostRecent),
    ]
  }()

  private let store = HKHealthStore()
  private let lock = NSLock()
  private var observers: [HKObserverQuery] = []
  private var pending: [HKObserverQueryCompletionHandler] = []
  private var notifying = false
  private var onChange: (() -> Void)?

  private init() {}

  // MARK: - 本机状态

  private static let serverKey = "oryn.health.server"
  private static let backfilledKey = "oryn.health.backfilled"

  static var available: Bool { HKHealthStore.isHealthDataAvailable() }

  /// 为哪台服务器开启的；nil = 没有开启。
  static var server: String? { UserDefaults.standard.string(forKey: serverKey) }

  /// 首次的完整同步是否已经成功。
  static var backfilled: Bool {
    get { UserDefaults.standard.bool(forKey: backfilledKey) }
    set { UserDefaults.standard.set(newValue, forKey: backfilledKey) }
  }

  // MARK: - 开关

  private static var sampleTypes: [HKSampleType] {
    var out: [HKSampleType] = quantities.compactMap { HKObjectType.quantityType(forIdentifier: $0.id) }
    if let sleep = HKObjectType.categoryType(forIdentifier: .sleepAnalysis) { out.append(sleep) }
    out.append(HKObjectType.workoutType())
    return out
  }

  /// 弹系统授权页（已经答过时系统不再弹）。主人在页面里拒绝读取不算失败，App 也无从得知。
  func enable(server: String, completion: @escaping (Failure?) -> Void) {
    guard Self.available else {
      completion(.unsupported)
      return
    }
    store.requestAuthorization(toShare: nil, read: Set(Self.sampleTypes)) { ok, error in
      guard ok, error == nil else {
        PushLog.info("health.enable ok=false code=\((error as NSError?)?.code ?? 0)")
        completion(.failed)
        return
      }
      UserDefaults.standard.set(server, forKey: Self.serverKey)
      Self.backfilled = false
      self.observe()
      completion(nil)
    }
  }

  func disable() {
    UserDefaults.standard.removeObject(forKey: Self.serverKey)
    UserDefaults.standard.removeObject(forKey: Self.backfilledKey)
    lock.lock()
    let running = observers
    observers = []
    lock.unlock()
    running.forEach(store.stop)
    done()
    if Self.available { store.disableAllBackgroundDelivery { _, _ in } }
  }

  /// 启动时接上回调；已开启时重新注册观察者（HealthKit 要求每次启动都注册，后台投递才有人接）。
  func start(onChange: @escaping () -> Void) {
    lock.lock()
    self.onChange = onChange
    lock.unlock()
    if Self.server != nil, Self.available { observe() }
  }

  private func observe() {
    lock.lock()
    guard observers.isEmpty else {
      lock.unlock()
      return
    }
    let types = Self.sampleTypes
    observers = types.map { type in
      HKObserverQuery(sampleType: type, predicate: nil) { [weak self] _, completion, error in
        guard let self, error == nil else {
          completion()
          return
        }
        self.changed(completion)
      }
    }
    let queries = observers
    lock.unlock()
    queries.forEach(store.execute)
    for type in types {
      store.enableBackgroundDelivery(for: type, frequency: .hourly) { ok, error in
        if !ok { PushLog.info("health.background ok=false code=\((error as NSError?)?.code ?? 0)") }
      }
    }
  }

  private func changed(_ completion: @escaping HKObserverQueryCompletionHandler) {
    lock.lock()
    pending.append(completion)
    let first = !notifying
    notifying = true
    lock.unlock()
    guard first else { return }
    DispatchQueue.global().asyncAfter(deadline: .now() + 2) {
      self.lock.lock()
      let notify = self.onChange
      self.lock.unlock()
      notify?()
    }
    DispatchQueue.global().asyncAfter(deadline: .now() + 25) { self.done() }
  }

  /// 同步结束（不论成败：下一次会重传最近几天）：向 HealthKit 应答攒着的投递。
  func done() {
    lock.lock()
    let waiting = pending
    pending = []
    notifying = false
    lock.unlock()
    waiting.forEach { $0() }
  }

  // MARK: - 读取

  private static func failure(_ error: Error) -> Failure {
    switch (error as? HKError)?.code {
    case .errorDatabaseInaccessible?: return .locked
    case .errorAuthorizationNotDetermined?: return .notDetermined
    default: return .failed
    }
  }

  /// 范围内没有数据（iOS 14+ 才有这个错误码）：不算失败。
  private static func isEmpty(_ error: Error) -> Bool {
    if #available(iOS 14.0, *) { return (error as? HKError)?.code == .errorNoData }
    return false
  }

  /// 收集并行查询的结果；第一个错误决定成败。
  private final class Collector {
    private let lock = NSLock()
    private var items: [HealthDayOut] = []
    private var failure: Failure?

    func add(_ new: [HealthDayOut]) {
      lock.lock()
      items += new
      lock.unlock()
    }
    func fail(_ f: Failure) {
      lock.lock()
      failure = failure ?? f
      lock.unlock()
    }
    var result: Result<[HealthDayOut], Failure> {
      lock.lock()
      defer { lock.unlock() }
      return failure.map(Result.failure) ?? .success(items)
    }
  }

  func read(days: Int, completion: @escaping (Result<HealthUploadOut, Failure>) -> Void) {
    guard Self.available else {
      completion(.failure(.unsupported))
      return
    }
    let tz = TimeZone.current
    var cal = Calendar(identifier: .gregorian)
    cal.timeZone = tz
    let now = Date()
    let today = cal.startOfDay(for: now)
    guard let first = cal.date(byAdding: .day, value: 1 - Swift.max(days, 1), to: today),
      let before = cal.date(byAdding: .day, value: -1, to: first)
    else {
      completion(.failure(.failed))
      return
    }
    let from = HealthSummary.day(first, tz)
    let to = HealthSummary.day(now, tz)
    let out = Collector()
    let group = DispatchGroup()

    for q in Self.quantities {
      guard let type = HKObjectType.quantityType(forIdentifier: q.id) else { continue }
      group.enter()
      let query = HKStatisticsCollectionQuery(
        quantityType: type, quantitySamplePredicate: HKQuery.predicateForSamples(withStart: first, end: now),
        options: q.options, anchorDate: first, intervalComponents: DateComponents(day: 1))
      query.initialResultsHandler = { _, collection, error in
        defer { group.leave() }
        if let error {
          if !Self.isEmpty(error) { out.fail(Self.failure(error)) }
          return
        }
        guard let collection else {
          out.fail(.failed)
          return
        }
        var items: [HealthDayOut] = []
        collection.enumerateStatistics(from: first, to: now) { stats, _ in
          func value(_ v: HKQuantity?) -> Double? {
            v.map { HealthSummary.round2($0.doubleValue(for: q.unit) * q.scale) }
          }
          let main: HKQuantity?
          if q.options.contains(.cumulativeSum) {
            main = stats.sumQuantity()
          } else if q.options.contains(.mostRecent) {
            main = stats.mostRecentQuantity()
          } else {
            main = stats.averageQuantity()
          }
          guard let v = value(main) else { return }
          items.append(
            HealthDayOut(
              date: HealthSummary.day(stats.startDate, tz), metric: q.metric, value: v,
              min: q.options.contains(.discreteMin) ? value(stats.minimumQuantity()) : nil,
              max: q.options.contains(.discreteMax) ? value(stats.maximumQuantity()) : nil))
        }
        out.add(items)
      }
      store.execute(query)
    }

    // 第一天的睡眠从前一晚开始，多取一天再按醒来的日期归日
    samples(HKObjectType.categoryType(forIdentifier: .sleepAnalysis), from: before, to: now, group: group, out: out) { found in
      let segments = found.compactMap { $0 as? HKCategorySample }.map {
        HealthSleepSegment(start: $0.startDate, end: $0.endDate, stage: $0.value)
      }
      return HealthSummary.sleep(segments, from: from, to: to, tz: tz)
    }
    samples(HKObjectType.workoutType(), from: first, to: now, group: group, out: out) { found in
      HealthSummary.workouts(
        found.compactMap { $0 as? HKWorkout }.map(Self.workout), from: from, to: to, tz: tz)
    }

    group.notify(queue: .global()) {
      completion(
        out.result.map {
          HealthUploadOut(timezone: tz.identifier, from: from, to: to, items: $0.filter(HealthSummary.valid))
        })
    }
  }

  private func samples(
    _ type: HKSampleType?, from: Date, to: Date, group: DispatchGroup, out: Collector,
    summarize: @escaping ([HKSample]) -> [HealthDayOut]
  ) {
    guard let type else { return }
    group.enter()
    store.execute(
      HKSampleQuery(
        sampleType: type, predicate: HKQuery.predicateForSamples(withStart: from, end: to), limit: HKObjectQueryNoLimit,
        sortDescriptors: nil
      ) { _, found, error in
        defer { group.leave() }
        if let error {
          if !Self.isEmpty(error) { out.fail(Self.failure(error)) }
          return
        }
        out.add(summarize(found ?? []))
      })
  }

  private static func workout(_ w: HKWorkout) -> HealthWorkoutOut {
    var energy = w.totalEnergyBurned
    var distance = w.totalDistance
    if #available(iOS 16.0, *) {
      func sum(_ id: HKQuantityTypeIdentifier) -> HKQuantity? { w.statistics(for: HKQuantityType(id))?.sumQuantity() }
      energy = sum(.activeEnergyBurned) ?? energy
      distance = sum(.distanceWalkingRunning) ?? sum(.distanceCycling) ?? sum(.distanceSwimming) ?? distance
    }
    return HealthWorkoutOut(
      type: name(w.workoutActivityType), start: HealthSummary.millis(w.startDate),
      minutes: HealthSummary.round2(Swift.min(w.duration / 60, 1_440)),
      energyKcal: energy.map { HealthSummary.round2($0.doubleValue(for: .kilocalorie())) },
      distanceKm: distance.map { HealthSummary.round2($0.doubleValue(for: .meterUnit(with: .kilo))) })
  }

  /// 常见运动的名字；其余一律 other（名字进对话，不能是任意文字）。
  private static func name(_ t: HKWorkoutActivityType) -> String {
    switch t {
    case .running: return "running"
    case .walking: return "walking"
    case .hiking: return "hiking"
    case .cycling: return "cycling"
    case .swimming: return "swimming"
    case .yoga: return "yoga"
    case .pilates: return "pilates"
    case .rowing: return "rowing"
    case .elliptical: return "elliptical"
    case .stairClimbing, .stairs: return "stairClimbing"
    case .traditionalStrengthTraining: return "traditionalStrengthTraining"
    case .functionalStrengthTraining: return "functionalStrengthTraining"
    case .coreTraining: return "coreTraining"
    case .highIntensityIntervalTraining: return "highIntensityIntervalTraining"
    case .jumpRope: return "jumpRope"
    case .basketball: return "basketball"
    case .soccer: return "soccer"
    case .badminton: return "badminton"
    case .tableTennis: return "tableTennis"
    case .tennis: return "tennis"
    case .volleyball: return "volleyball"
    case .climbing: return "climbing"
    case .downhillSkiing: return "downhillSkiing"
    case .snowboarding: return "snowboarding"
    case .martialArts: return "martialArts"
    case .taiChi: return "taiChi"
    case .mindAndBody: return "mindAndBody"
    default: break
    }
    // iOS 14 加的种类按原始值认：插件的最低版本更低，枚举成员写不进 switch
    switch t.rawValue {
    case 77, 78: return "dance"
    case 80: return "cooldown"
    default: return "other"
    }
  }
}
