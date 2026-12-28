    // [DEBUG-d157] 截图和层级只用于独立诊断。
    let mode = ProcessInfo.processInfo.environment["PROBE_MODE"]!
    let dir = URL(fileURLWithPath: ProcessInfo.processInfo.environment["PROBE_DIR"]!)
    @MainActor func capture(_ name: String) throws {
      try XCUIScreen.main.screenshot().pngRepresentation.write(to: dir.appendingPathComponent(name + ".png"))
      try app.debugDescription.write(to: dir.appendingPathComponent(name + ".txt"), atomically: true, encoding: .utf8)
      try FileManager.default.copyItem(atPath: log, toPath: dir.appendingPathComponent(name + ".jsonl").path)
    }
    if mode == "delay" { Thread.sleep(forTimeInterval: 75) }
    if mode == "expanded" { sheet.swipeUp() }
    try capture("before")
    let target = point(app, app.frame.midX, 100)
    if mode == "hold" { target.press(forDuration: 1.6) } else { target.tap() }
    do {
      try until("download.share（dismissed）", timeout: 10) { logHas(log, result: "dismissed") }
      try until("页面恢复可点", timeout: 10) { !sheet.exists && link.isHittable }
      try capture("after")
    } catch {
      try capture("failure")
      throw error
    }
