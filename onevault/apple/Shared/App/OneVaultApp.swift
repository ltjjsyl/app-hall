import SwiftUI
#if os(macOS)
import AppKit
#endif

@available(macOS 14.0, iOS 17.0, *)
@main
struct OneVaultApp: App {
    @State private var viewModel: AppViewModel
    #if os(macOS)
    @State private var quickAccess: QuickAccessPanelController
    #endif
    @Environment(\.scenePhase) private var scenePhase

    init() {
        let vm = AppViewModel()
        _viewModel = State(initialValue: vm)
        #if os(macOS)
        _quickAccess = State(initialValue: QuickAccessPanelController(viewModel: vm))
        #endif
    }

    var body: some Scene {
        WindowGroup {
            RootContainerView(viewModel: viewModel)
                .onChange(of: scenePhase) { _, newPhase in
                    #if os(iOS)
                    if newPhase == .background {
                        viewModel.lockVault()
                    }
                    #endif
                }
                #if os(macOS)
                .onReceive(NSWorkspace.shared.notificationCenter.publisher(for: NSWorkspace.screensDidSleepNotification)) { _ in
                    viewModel.lockVault()
                }
                .onReceive(NSWorkspace.shared.notificationCenter.publisher(for: NSWorkspace.sessionDidResignActiveNotification)) { _ in
                    viewModel.lockVault()
                }
                #endif
        }
        #if os(macOS)
        .defaultSize(width: 1080, height: 700)

        MenuBarExtra("OneVault", systemImage: "lock.shield.fill") {
            VStack(alignment: .leading, spacing: 8) {
                switch viewModel.state {
                case .unlocked:
                    Text("Vault Unlocked (\(viewModel.items.count) items)")
                        .font(.caption.bold())
                    Button("Open Quick Access Overlay") {
                        quickAccess.togglePanel()
                    }
                    .keyboardShortcut(" ", modifiers: [.command, .shift])
                    Divider()
                    ForEach(viewModel.items.prefix(6), id: \.id) { item in
                        Button("\(item.title) — \(item.subtitle)") {
                            if let detail = try? viewModel.client.getItemDetail(itemId: item.id),
                               let pw = detail.password {
                                viewModel.copyConcealed(pw, label: item.title)
                            }
                        }
                    }
                    Divider()
                    Button("Lock Vault Immediately") {
                        viewModel.lockVault()
                    }
                    .keyboardShortcut("l", modifiers: [.command, .shift])
                default:
                    Text("OneVault is Locked")
                        .foregroundStyle(.secondary)
                    Button("Unlock with Touch ID") {
                        viewModel.unlockWithBiometrics()
                    }
                }
            }
            .padding(8)
        }
        #endif
    }
}

@available(macOS 14.0, iOS 17.0, *)
struct RootContainerView: View {
    @Bindable var viewModel: AppViewModel

    var body: some View {
        Group {
            switch viewModel.state {
            case .uninitialized:
                OnboardingView(viewModel: viewModel)
            case .onboardingEmergencyKit(let bundle):
                EmergencyKitConfirmationView(bundle: bundle) {
                    viewModel.confirmEmergencyKitSaved()
                }
            case .locked(let email):
                UnlockView(email: email, viewModel: viewModel)
            case .unlocked:
                MainVaultSplitView(viewModel: viewModel)
            }
        }
        .alert(
            "Security Notice",
            isPresented: Binding(
                get: { viewModel.errorMessage != nil },
                set: { if !$0 { viewModel.errorMessage = nil } }
            )
        ) {
            Button("OK", role: .cancel) { viewModel.errorMessage = nil }
        } message: {
            Text(viewModel.errorMessage ?? "")
        }
    }
}
