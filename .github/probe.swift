    // [DEBUG-d157] 截图和层级只用于独立诊断。
    let dir = URL(fileURLWithPath: ProcessInfo.processInfo.environment["PROBE_DIR"]!)
    @MainActor func capture(_ name: String) throws {
      try XCUIScreen.main.screenshot().pngRepresentation.write(to: dir.appendingPathComponent(name + ".png"))
      try app.debugDescription.write(to: dir.appendingPathComponent(name + ".txt"), atomically: true, encoding: .utf8)
      try FileManager.default.copyItem(atPath: log, toPath: dir.appendingPathComponent(name + ".jsonl").path)
    }
    func countDismissed() throws -> Int {
      try String(contentsOfFile: log, encoding: .utf8).components(separatedBy: "\"result\":\"dismissed\"").count - 1
    }
    for test in ["press310", "press400", "drag", "cancel", "exterior"] {
      let old = try countDismissed()
      try capture(test + "-before")
      let rect = sheet.frame
      let dimmer = app.otherElements["PopoverDismissRegion"].firstMatch
      let target = point(app, rect.midX, 100)
      switch test {
      case "press310": target.press(forDuration: 0.31)
      case "press400": target.press(forDuration: 0.40)
      case "drag":
        let from = point(app, rect.midX, rect.minY + 16)
        from.press(forDuration: 0.05, thenDragTo: point(app, rect.midX, rect.maxY - 22), withVelocity: .fast, thenHoldForDuration: 0.1)
      case "cancel":
        point(app, save.frame.midX, save.frame.midY).tap()
        let cancel = app.buttons.matching(NSPredicate(format: "label IN %@", ["Cancel", "取消"])).firstMatch
        try until("可取消", timeout: 30) { cancel.exists && cancel.isHittable }
        try capture("files")
        cancel.tap()
      default:
        try until("有可点击遮罩", timeout: 10) { dimmer.isHittable }
        dimmer.tap()
      }
      let dismissed = try poll(timeout: 3) { try countDismissed() > old }
      try capture(test + "-after")
      print("[DEBUG-d157] \(test) dismissed=\(dismissed) rect=\(rect)")
      if dismissed {
        try until("恢复", timeout: 15) { !sheet.exists && link.isHittable }
        if test != "exterior" {
          link.tap()
          try until("下一次下载", timeout: 60) { save.exists && sheet.exists }
        }
      } else if !sheet.exists { throw E2EFailure("分享面板消失但未应答") }
    }
    guard try countDismissed() > 0 else { throw E2EFailure("未关闭") }
