import CloudWindowKit
import SwiftUI

struct PairingSheetView: View {
    let session: RelaySessionClient
    @Environment(\.dismiss) private var dismiss
    @State private var pairingCode = ""
    @State private var isApproving = false
    @State private var errorMessage: String?

    var body: some View {
        NavigationStack {
            Form {
                Section {
                    TextField("例如 CW-4829", text: $pairingCode)
                        .textInputAutocapitalization(.characters)
                        .autocorrectionDisabled()
                        .font(.system(.title3, design: .monospaced))
                } header: {
                    Text("6 位设备配对码")
                } footer: {
                    Text("配对时将通过 X25519 ECDH 端到端加密下发你的账户主密钥 (AMK)，中继服务器永远无法解密你的浏览器登录态。")
                }

                if let errorMessage {
                    Section {
                        Text(errorMessage)
                            .foregroundStyle(.red)
                            .font(.footnote)
                    }
                }

                Section {
                    Button {
                        Task { await approve() }
                    } label: {
                        HStack {
                            Spacer()
                            if isApproving {
                                ProgressView()
                            } else {
                                Label("Face ID 授权并同步登录态", systemImage: "faceid")
                                    .fontWeight(.semibold)
                            }
                            Spacer()
                        }
                    }
                    .disabled(pairingCode.trimmingCharacters(in: .whitespaces).isEmpty || isApproving)
                }
            }
            .navigationTitle("配对新 Agent")
            .navigationBarTitleDisplayMode(.inline)
            .toolbar {
                ToolbarItem(placement: .cancellationAction) {
                    Button("取消") { dismiss() }
                }
            }
        }
    }

    private func approve() async {
        isApproving = true
        errorMessage = nil
        do {
            try await session.approveAgentPairing(pairingCode: pairingCode)
            dismiss()
        } catch {
            errorMessage = "配对失败：\(error.localizedDescription)"
        }
        isApproving = false
    }
}
