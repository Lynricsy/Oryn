// 分享扩展的界面（SwiftUI，iOS 15 起）：上面是分享内容的摘要（降采样缩略图、文件名、文字与网址），中间是落点列表
// （「新线程」固定第一项，选中时可选项目；其余先显示组内快照，再用设备令牌刷新），底部是一行输入框与主按钮
// （有字时「发送」，没字时「存入 Oryn」），发送中显示进度与「停止」。
import SwiftUI

struct ShareView: View {
  @ObservedObject var model: ShareModel

  var body: some View {
    NavigationView {
      content
        .navigationTitle("Oryn")
        .navigationBarTitleDisplayMode(.inline)
        .toolbar {
          ToolbarItem(placement: .cancellationAction) {
            if !isFinal {
              Button(L10n.t(model.phase == .working ? "action.stop" : "cancel")) { model.cancel() }
            }
          }
        }
    }
    .navigationViewStyle(.stack)
  }

  private var isFinal: Bool {
    switch model.phase {
    case .done, .blocked: return true
    default: return false
    }
  }

  @ViewBuilder private var content: some View {
    switch model.phase {
    case .blocked(let message):
      notice(systemImage: "link", message: message) {
        Button(L10n.t("close")) { model.close() }
          .buttonStyle(.borderedProminent)
      }
    case .done(let message):
      notice(systemImage: "checkmark.circle", message: message) { EmptyView() }
    case .loading, .ready, .working:
      VStack(spacing: 0) {
        List {
          summary
          targetSection
        }
        .listStyle(.insetGrouped)
        .disabled(model.phase == .working)
        bottomBar
      }
    }
  }

  private func notice<Accessory: View>(
    systemImage: String, message: String, @ViewBuilder accessory: () -> Accessory
  ) -> some View {
    VStack(spacing: 16) {
      Image(systemName: systemImage)
        .font(.system(size: 40, weight: .regular))
        .foregroundColor(.accentColor)
      Text(message)
        .font(.body)
        .multilineTextAlignment(.center)
      accessory()
    }
    .padding(32)
    .frame(maxWidth: .infinity, maxHeight: .infinity)
  }

  // MARK: - 摘要

  @ViewBuilder private var summary: some View {
    Section {
      if model.phase == .loading {
        HStack(spacing: 8) {
          ProgressView()
          Text(L10n.t("status.loading")).foregroundColor(.secondary)
        }
      }
      if !model.content.files.isEmpty {
        ScrollView(.horizontal, showsIndicators: false) {
          HStack(spacing: 8) {
            ForEach(model.content.files) { file in
              fileChip(file)
            }
          }
          .padding(.vertical, 4)
        }
      }
      if let text = model.content.sharedText {
        Text(text)
          .font(.callout)
          .foregroundColor(.secondary)
          .lineLimit(3)
      }
      if model.content.skipped > 0 {
        Text(L10n.f("files.skipped", model.content.skipped))
          .font(.footnote)
          .foregroundColor(.orange)
      }
    }
  }

  private func fileChip(_ file: StagedFile) -> some View {
    VStack(spacing: 4) {
      Group {
        if let image = model.thumbnails[file.file] {
          Image(uiImage: image).resizable().scaledToFill()
        } else {
          Image(systemName: file.isImage ? "photo" : "doc")
            .font(.system(size: 26))
            .foregroundColor(.secondary)
        }
      }
      .frame(width: 64, height: 64)
      .background(Color(UIColor.secondarySystemBackground))
      .clipShape(RoundedRectangle(cornerRadius: 10, style: .continuous))
      Text(file.name)
        .font(.caption2)
        .lineLimit(1)
        .truncationMode(.middle)
        .frame(width: 64)
    }
  }

  // MARK: - 落点

  private var targetSection: some View {
    Section {
      row(
        title: L10n.t("target.new"), image: nil, systemImage: "plus.bubble",
        selected: model.choice == .newThread
      ) { model.choice = .newThread }
      if model.choice == .newThread && !model.projects.isEmpty {
        Picker(L10n.t("project"), selection: $model.projectId) {
          Text(L10n.t("project.none")).tag(String?.none)
          ForEach(model.projects, id: \.id) { p in
            Text(p.name).tag(Optional(p.id))
          }
        }
      }
      ForEach(model.targets, id: \.key) { t in
        row(
          title: title(t), image: model.avatars[t.key], systemImage: "bubble.left",
          selected: model.choice == .target(t.key)
        ) { model.choice = .target(t.key) }
      }
    } header: {
      HStack(spacing: 6) {
        Text(L10n.t("section.targets"))
        if model.refreshing { ProgressView().scaleEffect(0.7) }
      }
    } footer: {
      Text(L10n.t(model.hasNote && model.choice == nil ? "hint.pick" : "hint.save"))
    }
  }

  private func title(_ t: IntakeTargetItem) -> String {
    if !t.title.isEmpty { return t.title }
    return L10n.t(t.kind == "assistant" ? "target.assistant" : "target.untitled")
  }

  private func row(
    title: String, image: UIImage?, systemImage: String, selected: Bool,
    action: @escaping () -> Void
  ) -> some View {
    Button(action: action) {
      HStack(spacing: 12) {
        Group {
          if let image {
            Image(uiImage: image).resizable()
          } else {
            Image(systemName: systemImage)
              .font(.system(size: 16, weight: .medium))
              .foregroundColor(.accentColor)
              .frame(maxWidth: .infinity, maxHeight: .infinity)
              .background(Color(UIColor.secondarySystemBackground))
          }
        }
        .frame(width: 32, height: 32)
        .clipShape(Circle())
        Text(title)
          .foregroundColor(.primary)
          .lineLimit(1)
        Spacer(minLength: 8)
        if selected {
          Image(systemName: "checkmark").foregroundColor(.accentColor)
        }
      }
    }
    .accessibilityAddTraits(selected ? .isSelected : [])
  }

  // MARK: - 底部

  private var bottomBar: some View {
    VStack(spacing: 8) {
      if model.phase == .working {
        ProgressView(value: model.progress)
        Text(model.status)
          .font(.footnote)
          .foregroundColor(.secondary)
          .frame(maxWidth: .infinity, alignment: .leading)
      } else {
        HStack(spacing: 8) {
          TextField(L10n.t("note.placeholder"), text: $model.note)
            .textFieldStyle(.roundedBorder)
            .submitLabel(model.hasNote ? .send : .done)
            .onSubmit { model.submit() }
          Button(model.primaryTitle) { model.submit() }
            .buttonStyle(.borderedProminent)
            .disabled(!model.primaryEnabled)
        }
      }
    }
    .padding(.horizontal, 16)
    .padding(.vertical, 10)
    .background(Color(UIColor.systemBackground))
  }
}
