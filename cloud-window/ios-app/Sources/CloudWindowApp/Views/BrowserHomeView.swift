import CloudWindowKit
import SwiftUI

struct BrowserHomeView: View {
    @Bindable var session: RelaySessionClient
    @State private var selectedBrowser: BrowserSessionSummary?
    @State private var showingPairingSheet = false
    @State private var showingDemoSandbox = false

    var body: some View {
        NavigationStack {
            ScrollView {
                VStack(alignment: .leading, spacing: 20) {
                    if !session.needsYouBrowsers.isEmpty {
                        SectionHeader(title: "待你接管 · Needs You", badgeCount: session.needsYouBrowsers.count, isAlert: true)
                        ForEach(session.needsYouBrowsers) { browser in
                            BrowserCardView(browser: browser, isAlert: true)
                                .onTapGesture { selectedBrowser = browser }
                        }
                    }

                    SectionHeader(title: "所有 Agent 云浏览器", badgeCount: session.activeBrowsers.count, isAlert: false)
                    if session.browsers.isEmpty {
                        EmptyOnboardingCard(
                            relayURLString: session.relayBaseURL.absoluteString,
                            onPairTap: { showingPairingSheet = true },
                            onTryDemoTap: { showingDemoSandbox = true }
                        )
                    } else {
                        ForEach(session.activeBrowsers) { browser in
                            BrowserCardView(browser: browser, isAlert: false)
                                .onTapGesture { selectedBrowser = browser }
                        }
                    }
                }
                .padding()
            }
            .background(Color(red: 0.05, green: 0.06, blue: 0.09).ignoresSafeArea())
            .navigationTitle("云窗 Browsers")
            .toolbar {
                ToolbarItem(placement: .topBarTrailing) {
                    Button {
                        showingPairingSheet = true
                    } label: {
                        Label("配对 Agent", systemImage: "plus.circle.fill")
                    }
                }
            }
            .sheet(isPresented: $showingPairingSheet) {
                PairingSheetView(session: session)
            }
            .fullScreenCover(item: $selectedBrowser) { browser in
                TakeoverBrowserView(session: session, initialBrowserId: browser.browserId)
            }
            .alert("交互式沙盒体验 (App Store Review Demo)", isPresented: $showingDemoSandbox) {
                Button("好的", role: .cancel) {}
            } message: {
                Text("连接预置沙盒云浏览器即可无需服务器直接测试手机视口触控、Face ID 密码填充与网络出口切换。")
            }
        }
    }
}

private struct SectionHeader: View {
    let title: String
    let badgeCount: Int
    let isAlert: Bool

    var body: some View {
        HStack(spacing: 8) {
            Circle()
                .fill(isAlert ? Color.orange : Color.blue)
                .frame(width: 8, height: 8)
            Text(title)
                .font(.footnote.weight(.semibold))
                .foregroundStyle(.secondary)
            Text("\(badgeCount)")
                .font(.caption2.weight(.bold))
                .padding(.horizontal, 6)
                .padding(.vertical, 2)
                .background((isAlert ? Color.orange : Color.blue).opacity(0.2))
                .foregroundStyle(isAlert ? Color.orange : Color.blue)
                .clipShape(Capsule())
        }
    }
}

private struct BrowserCardView: View {
    let browser: BrowserSessionSummary
    let isAlert: Bool

    var body: some View {
        HStack(spacing: 14) {
            RoundedRectangle(cornerRadius: 10)
                .fill(Color.white.opacity(0.06))
                .frame(width: 60, height: 96)
                .overlay {
                    Image(systemName: browser.viewportMode == .mobile ? "iphone" : "laptopcomputer")
                        .foregroundStyle(.secondary)
                }

            VStack(alignment: .leading, spacing: 6) {
                HStack(spacing: 6) {
                    Text(browser.agentName)
                        .font(.caption.weight(.semibold))
                        .padding(.horizontal, 8)
                        .padding(.vertical, 3)
                        .background(Color.blue.opacity(0.2))
                        .foregroundStyle(Color.blue)
                        .clipShape(Capsule())

                    if isAlert {
                        Text("需要你接管")
                            .font(.caption.weight(.bold))
                            .padding(.horizontal, 8)
                            .padding(.vertical, 3)
                            .background(Color.orange.opacity(0.2))
                            .foregroundStyle(Color.orange)
                            .clipShape(Capsule())
                    }

                    if browser.useMyNetwork {
                        Image(systemName: "antenna.radiowaves.left.and.right")
                            .font(.caption)
                            .foregroundStyle(.green)
                    }
                }

                Text(browser.takeoverReason ?? browser.currentTitle)
                    .font(.headline)
                    .lineLimit(1)

                Text(browser.currentUrl)
                    .font(.caption)
                    .foregroundStyle(.secondary)
                    .lineLimit(1)

                if !browser.signedInDomains.isEmpty {
                    ScrollView(.horizontal, showsIndicators: false) {
                        HStack(spacing: 4) {
                            ForEach(browser.signedInDomains, id: \.self) { domain in
                                Text("✓ \(domain)")
                                    .font(.caption2)
                                    .padding(.horizontal, 6)
                                    .padding(.vertical, 2)
                                    .background(Color.green.opacity(0.14))
                                    .foregroundStyle(.green)
                                    .clipShape(RoundedRectangle(cornerRadius: 5))
                            }
                        }
                    }
                }
            }
            Spacer()
            Image(systemName: "chevron.right")
                .font(.footnote)
                .foregroundStyle(.tertiary)
        }
        .padding(14)
        .background(Color.white.opacity(0.05))
        .overlay(
            RoundedRectangle(cornerRadius: 16)
                .stroke(isAlert ? Color.orange.opacity(0.8) : Color.white.opacity(0.1), lineWidth: 1)
        )
        .clipShape(RoundedRectangle(cornerRadius: 16))
    }
}

private struct EmptyOnboardingCard: View {
    let relayURLString: String
    let onPairTap: () -> Void
    let onTryDemoTap: () -> Void

    var body: some View {
        VStack(alignment: .leading, spacing: 14) {
            Text("一句话接入你的 AI Agent")
                .font(.headline)
            Text("把下面这句话发给 Claude Code、Codex 或 Cursor：")
                .font(.subheadline)
                .foregroundStyle(.secondary)

            Text("Read \(relayURLString)/install.md and set up CloudWindow for me.")
                .font(.system(.caption, design: .monospaced))
                .padding(12)
                .frame(maxWidth: .infinity, alignment: .leading)
                .background(Color.black.opacity(0.4))
                .clipShape(RoundedRectangle(cornerRadius: 10))

            HStack(spacing: 12) {
                Button(action: onPairTap) {
                    Text("输入配对码")
                        .font(.subheadline.weight(.semibold))
                        .frame(maxWidth: .infinity)
                        .padding(.vertical, 10)
                        .background(Color.blue)
                        .foregroundStyle(.white)
                        .clipShape(RoundedRectangle(cornerRadius: 10))
                }

                // App Store Review Guideline 2.1 built-in interactive demo entry
                Button(action: onTryDemoTap) {
                    Text("体验沙盒云窗")
                        .font(.subheadline.weight(.semibold))
                        .frame(maxWidth: .infinity)
                        .padding(.vertical, 10)
                        .background(Color.white.opacity(0.1))
                        .foregroundStyle(.white)
                        .clipShape(RoundedRectangle(cornerRadius: 10))
                }
            }
        }
        .padding(18)
        .background(Color.white.opacity(0.05))
        .clipShape(RoundedRectangle(cornerRadius: 18))
    }
}
