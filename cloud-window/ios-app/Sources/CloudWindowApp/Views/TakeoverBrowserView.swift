import CloudWindowKit
import SwiftUI
import UIKit

struct TakeoverBrowserView: View {
    @Bindable var session: RelaySessionClient
    let initialBrowserId: String
    @Environment(\.dismiss) private var dismiss

    @State private var addressText = ""
    @State private var requestKeyboardFocus = false
    @State private var requestPasswordAutofill = false
    @State private var fillError: String?

    private var currentBrowser: BrowserSessionSummary? {
        session.browsers.first { $0.browserId == initialBrowserId }
    }

    var body: some View {
        VStack(spacing: 0) {
            // Top Handoff Status Bar
            HStack(spacing: 10) {
                Button {
                    session.unsubscribeScreencast(browserId: initialBrowserId)
                    dismiss()
                } label: {
                    Image(systemName: "chevron.down")
                        .font(.body.weight(.semibold))
                        .padding(8)
                        .background(Color.white.opacity(0.1))
                        .clipShape(Circle())
                }

                VStack(alignment: .leading, spacing: 2) {
                    Text(currentBrowser?.agentName ?? "Cloud Browser")
                        .font(.caption.weight(.bold))
                        .foregroundStyle(.orange)
                    Text(currentBrowser?.takeoverReason ?? "手机原生触控接管中")
                        .font(.caption2)
                        .foregroundStyle(.secondary)
                        .lineLimit(1)
                }

                Spacer()

                Button {
                    session.handBackToAgent(browserId: initialBrowserId)
                    UIApplication.shared.isIdleTimerDisabled = false
                    dismiss()
                } label: {
                    Label("交还给 Agent", systemImage: "checkmark.circle.fill")
                        .font(.footnote.weight(.bold))
                        .padding(.horizontal, 12)
                        .padding(.vertical, 7)
                        .background(Color.green)
                        .foregroundStyle(.black)
                        .clipShape(Capsule())
                }
            }
            .padding(.horizontal, 14)
            .padding(.vertical, 10)
            .background(Color(red: 0.10, green: 0.09, blue: 0.07))

            // Live Mobile-Layout Cloud Browser Canvas + Hidden Native Input/Autofill Responder Bridge
            ZStack {
                TouchScreencastCanvasView(
                    frameData: session.latestFrameDataByBrowser[initialBrowserId],
                    remoteViewportSize: CGSize(
                        width: currentBrowser?.viewportWidth ?? 393,
                        height: currentBrowser?.viewportHeight ?? 852
                    ),
                    onTap: { pt in
                        session.sendTap(browserId: initialBrowserId, x: Int(pt.x), y: Int(pt.y))
                    },
                    onScroll: { origin, delta in
                        session.sendScroll(
                            browserId: initialBrowserId,
                            x: Int(origin.x),
                            y: Int(origin.y),
                            deltaX: Int(delta.x),
                            deltaY: Int(delta.y)
                        )
                    }
                )

                // Invisible UIKit Responder Bridge handling CJK Pinyin IME, Pasteboard & Apple Passwords / 1Password AutoFill
                AutofillKeyboardBridge(
                    focusedInput: currentBrowser?.focusedInput,
                    forceKeyboardFocus: $requestKeyboardFocus,
                    triggerPasswordAutofill: $requestPasswordAutofill,
                    onCommittedText: { text in
                        session.sendCommittedText(browserId: initialBrowserId, text: text)
                    },
                    onSpecialKey: { key in
                        session.sendSpecialKey(browserId: initialBrowserId, key: key)
                    },
                    onAutofillCredentialsPicked: { username, password, otp in
                        guard let browser = currentBrowser else { return }
                        do {
                            let creds = FillCredentials(
                                username: username,
                                password: password,
                                otp: otp,
                                autoSubmit: true
                            )
                            try session.fillCredentialsWithOneTimeKey(browser: browser, credentials: creds)
                        } catch {
                            fillError = error.localizedDescription
                        }
                    }
                )
                .frame(width: 1, height: 1)
                .opacity(0.01)
            }
            .frame(maxWidth: .infinity, maxHeight: .infinity)
            .background(Color.black)

            // Safari-style Bottom Thumb Bar
            VStack(spacing: 10) {
                HStack(spacing: 8) {
                    Image(systemName: "lock.fill")
                        .font(.caption)
                        .foregroundStyle(.green)

                    TextField("输入网址", text: $addressText)
                        .textInputAutocapitalization(.never)
                        .autocorrectionDisabled()
                        .keyboardType(.URL)
                        .font(.footnote)
                        .onSubmit {
                            var target = addressText.trimmingCharacters(in: .whitespaces)
                            if !target.hasPrefix("http://") && !target.hasPrefix("https://") {
                                target = "https://" + target
                            }
                            session.navigate(browserId: initialBrowserId, url: target)
                        }

                    Button {
                        if let browser = currentBrowser {
                            let nextMode: ViewportMode = browser.viewportMode == .mobile ? .desktop : .mobile
                            session.setViewportMode(browserId: initialBrowserId, mode: nextMode)
                        }
                    } label: {
                        Image(systemName: currentBrowser?.viewportMode == .desktop ? "iphone" : "desktopcomputer")
                            .font(.footnote)
                    }
                }
                .padding(.horizontal, 12)
                .padding(.vertical, 8)
                .background(Color.white.opacity(0.08))
                .clipShape(RoundedRectangle(cornerRadius: 12))

                HStack(spacing: 12) {
                    Button {
                        requestKeyboardFocus = true
                    } label: {
                        Label("键盘", systemImage: "keyboard")
                            .font(.caption.weight(.semibold))
                            .frame(maxWidth: .infinity)
                            .padding(.vertical, 8)
                            .background(Color.white.opacity(0.08))
                            .clipShape(RoundedRectangle(cornerRadius: 10))
                    }

                    Button {
                        requestPasswordAutofill = true
                    } label: {
                        Label("填充密码", systemImage: "key.viewfinder")
                            .font(.caption.weight(.semibold))
                            .frame(maxWidth: .infinity)
                            .padding(.vertical, 8)
                            .background(Color.orange.opacity(0.22))
                            .foregroundStyle(.orange)
                            .clipShape(RoundedRectangle(cornerRadius: 10))
                    }

                    Button {
                        guard let browser = currentBrowser else { return }
                        let next = !browser.useMyNetwork
                        // Prevent auto-lock while actively tunneling browser verification traffic in foreground
                        UIApplication.shared.isIdleTimerDisabled = next
                        session.setUseMyNetwork(browserId: initialBrowserId, enabled: next)
                    } label: {
                        Label(
                            (currentBrowser?.useMyNetwork == true) ? "我的网络: 开" : "用我的网络",
                            systemImage: "antenna.radiowaves.left.and.right"
                        )
                        .font(.caption.weight(.semibold))
                        .frame(maxWidth: .infinity)
                        .padding(.vertical, 8)
                        .background((currentBrowser?.useMyNetwork == true) ? Color.green.opacity(0.24) : Color.white.opacity(0.08))
                        .foregroundStyle((currentBrowser?.useMyNetwork == true) ? .green : .white)
                        .clipShape(RoundedRectangle(cornerRadius: 10))
                    }
                }
            }
            .padding(.horizontal, 14)
            .padding(.top, 10)
            .padding(.bottom, 12)
            .background(Color(red: 0.09, green: 0.11, blue: 0.16))
        }
        .onAppear {
            addressText = currentBrowser?.currentUrl ?? ""
            session.subscribeScreencast(browserId: initialBrowserId)
        }
        .onChange(of: currentBrowser?.currentUrl) { _, newUrl in
            if let newUrl {
                addressText = newUrl
            }
        }
    }
}
