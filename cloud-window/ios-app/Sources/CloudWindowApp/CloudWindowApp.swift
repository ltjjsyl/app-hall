import CloudWindowKit
import SwiftUI
import UIKit

@main
struct CloudWindowApp: App {
    @Environment(\.scenePhase) private var scenePhase
    @State private var session = RelaySessionClient(
        relayBaseURL: URL(string: ProcessInfo.processInfo.environment["CLOUD_WINDOW_RELAY"] ?? "https://api.cloudwindow.example")!,
        accountId: UserDefaults.standard.string(forKey: "cw_account_id") ?? "usr_default"
    )
    @State private var backgroundDrainTask: UIBackgroundTaskIdentifier = .invalid

    var body: some Scene {
        WindowGroup {
            BrowserHomeView(session: session)
                .preferredColorScheme(.dark)
                .onAppear {
                    session.connect()
                }
        }
        .onChange(of: scenePhase) { _, newPhase in
            handleScenePhaseTransition(newPhase)
        }
    }

    /// App Store Guideline 2.5.4 compliant lifecycle handling:
    /// Keeps "Use My Network" alive while foregrounded, and uses a standard ~30s `beginBackgroundTask`
    /// to cleanly drain in-flight HTTP requests before disconnecting when suspended.
    private func handleScenePhaseTransition(_ phase: ScenePhase) {
        switch phase {
        case .active:
            if backgroundDrainTask != .invalid {
                UIApplication.shared.endBackgroundTask(backgroundDrainTask)
                backgroundDrainTask = .invalid
            }
            session.connect()

        case .background:
            UIApplication.shared.isIdleTimerDisabled = false
            backgroundDrainTask = UIApplication.shared.beginBackgroundTask(withName: "CloudWindowNetworkDrain") {
                session.disconnectForBackground()
                if backgroundDrainTask != .invalid {
                    UIApplication.shared.endBackgroundTask(backgroundDrainTask)
                    backgroundDrainTask = .invalid
                }
            }

        case .inactive:
            break
        @unknown default:
            break
        }
    }
}
