    // [DEBUG-d157] 在同一进程里分别留下未关闭的浮层，观察真实触摸和后续下载。
    let dir = URL(fileURLWithPath: ProcessInfo.processInfo.environment["PROBE_DIR"]!)
    @MainActor func capture(_ name: String) throws {
      try XCUIScreen.main.screenshot().pngRepresentation.write(to: dir.appendingPathComponent(name + ".png"))
      try app.debugDescription.write(to: dir.appendingPathComponent(name + ".txt"), atomically: true, encoding: .utf8)
      try FileManager.default.copyItem(atPath: log, toPath: dir.appendingPathComponent(name + ".jsonl").path)
    }
    func countResult(_ name: String) throws -> Int {
      try String(contentsOfFile: log, encoding: .utf8).components(separatedBy: "\"result\":\"\(name)\"").count - 1
    }
    @MainActor func next() throws {
      try until("网页可点", timeout: 30) { !sheet.exists && link.isHittable }
      link.tap()
      try until("新下载已可选去处", timeout: 60) { sheet.exists && save.exists && app.otherElements["PopoverDismissRegion"].firstMatch.isHittable }
    }
    @MainActor func leaveOpen(_ name: String) throws {
      let old = try countResult("dismissed")
      point(app, app.frame.midX, 100).press(forDuration: 1.6)
      try capture(name + "-held")
      guard sheet.exists, try countResult("dismissed") == old else { throw E2EFailure("\(name) 没复现按住未关") }
      print("[DEBUG-d157] \(name) still open; link=\(link.isHittable)")
    }
    do {
      _ = try checkpoint("first-saved")
      for name in ["outside", "drag", "cancel", "background"] {
        if name != "outside" { try next() }
        try leaveOpen(name)
        let old = try countResult("dismissed")
        switch name {
        case "drag":
          let rect = sheet.frame
          point(app, rect.midX, rect.minY + 16).press(forDuration: 0.05, thenDragTo: point(app, rect.midX, rect.maxY - 22), withVelocity: .fast, thenHoldForDuration: 0.1)
        case "cancel":
          point(app, save.frame.midX, save.frame.midY).tap()
          let cancel = app.buttons.matching(NSPredicate(format: "label IN %@", ["Cancel", "取消"])).firstMatch
          try until("可取消", timeout: 30) { cancel.exists && cancel.isHittable }
          try capture("files")
          cancel.tap()
        case "background":
          XCUIDevice.shared.press(.home)
          try until("后台", timeout: 15) { app.state == .runningBackground || app.state == .runningBackgroundSuspended }
          try XCUIScreen.main.screenshot().pngRepresentation.write(to: dir.appendingPathComponent("home.png"))
          app.activate()
          try until("前台", timeout: 15) { app.state == .runningForeground }
        default: break
        }
        try capture(name + "-before-close")
        if sheet.exists {
          try until("分享页能关闭", timeout: 30) { app.otherElements["PopoverDismissRegion"].firstMatch.isHittable }
          point(app, app.frame.midX, 100).tap()
        }
        try until("\(name) 关闭并恢复", timeout: 60) { try countResult("dismissed") == old + 1 && !sheet.exists && link.isHittable }
        _ = try checkpoint(name)
        try capture(name + "-closed")
      }
      try next()
      point(app, save.frame.midX, save.frame.midY).tap()
      try until("恢复后再次存储", timeout: 60) { confirm.exists && confirm.isEnabled && confirm.isHittable }
      confirm.tap()
      try until("再次存储成功", timeout: 60) { try countResult("shared") == 2 && !sheet.exists && link.isHittable }
      try capture("saved-again")
      try next()
      try leaveOpen("restart")
      _ = try checkpoint("restart")
      try until("冷启动后页面可用", timeout: 75) { app.state == .runningForeground && link.exists && link.isHittable && !sheet.exists }
      try capture("restarted")
      try next()
      app.otherElements["PopoverDismissRegion"].firstMatch.tap()
      try until("重开后新下载关闭", timeout: 60) { try countResult("dismissed") == 5 && !sheet.exists && link.isHittable }
      try capture("restarted-closed")
    } catch {
      try capture("failed")
      throw error
    }
