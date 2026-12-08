#if os(macOS)
import AppKit
import SwiftUI

/// 1Password-style floating Spotlight overlay (`Quick Access`) on macOS for instant keyboard-driven
/// credential lookup and concealed clipboard copy without switching spaces.
@available(macOS 14.0, *)
@MainActor
public final class QuickAccessPanelController {
    private var panel: NSPanel?
    private let viewModel: AppViewModel

    public init(viewModel: AppViewModel) {
        self.viewModel = viewModel
    }

    public func togglePanel() {
        if let existing = panel, existing.isVisible {
            existing.orderOut(nil)
            return
        }
        showPanel()
    }

    public func showPanel() {
        if panel == nil {
            let newPanel = NSPanel(
                contentRect: NSRect(x: 0, y: 0, width: 560, height: 360),
                styleMask: [.titled, .fullSizeContentView, .nonactivatingPanel, .closable],
                backing: .buffered,
                defer: false
            )
            newPanel.isFloatingPanel = true
            newPanel.level = .floating
            newPanel.titleVisibility = .hidden
            newPanel.titlebarAppearsTransparent = true
            newPanel.collectionBehavior = [.canJoinAllSpaces, .fullScreenAuxiliary]
            newPanel.contentView = NSHostingView(
                rootView: QuickAccessSearchOverlay(viewModel: viewModel) { [weak newPanel] in
                    newPanel?.orderOut(nil)
                }
            )
            panel = newPanel
        }
        panel?.center()
        panel?.makeKeyAndOrderFront(nil)
        NSApp.activate(ignoringOtherApps: true)
    }
}

@available(macOS 14.0, *)
private struct QuickAccessSearchOverlay: View {
    @Bindable var viewModel: AppViewModel
    let onClose: () -> Void

    var body: some View {
        VStack(spacing: 0) {
            HStack {
                Image(systemName: "magnifyingglass")
                    .foregroundStyle(.secondary)
                TextField("Quick Access — Search OneVault...", text: $viewModel.searchQuery)
                    .textFieldStyle(.plain)
                    .font(.title3)
            }
            .padding(16)

            Divider()

            List(viewModel.items.prefix(12), id: \.id) { item in
                HStack {
                    VStack(alignment: .leading) {
                        Text(item.title).font(.headline)
                        Text(item.subtitle).font(.caption).foregroundStyle(.secondary)
                    }
                    Spacer()
                    Button("Copy Password") {
                        if let detail = try? viewModel.client.getItemDetail(itemId: item.id),
                           let pw = detail.password {
                            viewModel.copyConcealed(pw, label: item.title)
                            onClose()
                        }
                    }
                    .buttonStyle(.borderedProminent)
                }
            }
        }
        .frame(width: 560, height: 360)
    }
}
#endif
