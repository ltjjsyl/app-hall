import ActivityKit
import SwiftUI

public struct AgentTakeoverActivityAttributes: ActivityAttributes {
    public struct ContentState: Codable, Hashable {
        public var statusText: String
        public var needsHumanAttention: Bool
        public var currentDomain: String
        public var activeBrowserCount: Int
    }

    public var accountId: String
}

/// Dynamic Island & Lock Screen Live Activity configuration for instant one-tap takeover.
struct AgentTakeoverLiveActivityBanner: View {
    let state: AgentTakeoverActivityAttributes.ContentState

    var body: some View {
        HStack(spacing: 12) {
            Image(systemName: state.needsHumanAttention ? "exclamationmark.bubble.fill" : "globe")
                .font(.title3)
                .foregroundStyle(state.needsHumanAttention ? .orange : .blue)

            VStack(alignment: .leading, spacing: 2) {
                Text(state.needsHumanAttention ? "Agent 等待你接管" : "云窗运行中 (\(state.activeBrowserCount))")
                    .font(.subheadline.weight(.bold))
                Text("\(state.statusText) · \(state.currentDomain)")
                    .font(.caption)
                    .foregroundStyle(.secondary)
                    .lineLimit(1)
            }

            Spacer()

            if state.needsHumanAttention {
                Text("点此接管")
                    .font(.caption.weight(.bold))
                    .padding(.horizontal, 10)
                    .padding(.vertical, 5)
                    .background(Color.orange)
                    .foregroundStyle(.black)
                    .clipShape(Capsule())
            }
        }
        .padding(14)
    }
}
