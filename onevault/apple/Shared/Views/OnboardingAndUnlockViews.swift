import SwiftUI

@available(macOS 14.0, iOS 17.0, *)
struct OnboardingView: View {
    @Bindable var viewModel: AppViewModel
    @State private var email: String = ""
    @State private var masterPassword: String = ""
    @State private var confirmPassword: String = ""
    @State private var enableBiometrics: Bool = true

    var body: some View {
        VStack(spacing: 20) {
            Image(systemName: "lock.shield.fill")
                .font(.system(size: 56))
                .foregroundStyle(.tint)

            Text("Create Your Zero-Knowledge Vault")
                .font(.title2.bold())

            Text("Protected by Two-Secret Key Derivation (Argon2id Master Password + 128-bit Local Secret Key).")
                .font(.subheadline)
                .foregroundStyle(.secondary)
                .multilineTextAlignment(.center)
                .frame(maxWidth: 420)

            Form {
                TextField("Account Email", text: $email)
                    .textContentType(.emailAddress)
                SecureField("Master Password", text: $masterPassword)
                SecureField("Confirm Master Password", text: $confirmPassword)
                Toggle("Enable Touch ID / Face ID (Secure Enclave)", isOn: $enableBiometrics)
            }
            .frame(maxWidth: 420)

            Button("Initialize Encrypted Vault") {
                guard masterPassword == confirmPassword else {
                    viewModel.errorMessage = "Master passwords do not match."
                    return
                }
                viewModel.createAccount(
                    email: email,
                    masterPassword: masterPassword,
                    enableBiometrics: enableBiometrics
                )
            }
            .buttonStyle(.borderedProminent)
            .disabled(email.isEmpty || masterPassword.count < 8)
        }
        .padding(32)
    }
}

@available(macOS 14.0, iOS 17.0, *)
struct EmergencyKitConfirmationView: View {
    let bundle: FfiInitBundle
    let onConfirm: () -> Void
    @State private var acknowledged = false

    var body: some View {
        VStack(spacing: 20) {
            Image(systemName: "key.radiowaves.forward.fill")
                .font(.system(size: 48))
                .foregroundStyle(.orange)

            Text("Save Your Emergency Kit (Secret Key)")
                .font(.title2.bold())

            Text("Your 128-bit Secret Key never leaves your devices. You will need both your Master Password and this Secret Key to sign in on a new Mac or iPhone.")
                .font(.callout)
                .foregroundStyle(.secondary)
                .multilineTextAlignment(.center)
                .frame(maxWidth: 460)

            Text(bundle.secretKey)
                .font(.system(.body, design: .monospaced).bold())
                .padding()
                .background(.quaternary, in: RoundedRectangle(cornerRadius: 10))
                .textSelection(.enabled)

            Toggle("I have stored my Secret Key in a safe offline location", isOn: $acknowledged)
                .frame(maxWidth: 420)

            Button("Continue to Vault") {
                onConfirm()
            }
            .buttonStyle(.borderedProminent)
            .disabled(!acknowledged)
        }
        .padding(32)
    }
}

@available(macOS 14.0, iOS 17.0, *)
struct UnlockView: View {
    let email: String
    @Bindable var viewModel: AppViewModel
    @State private var masterPassword: String = ""
    @State private var manualSecretKey: String = ""
    @State private var showSecretKeyInput: Bool = false

    var body: some View {
        VStack(spacing: 18) {
            Image(systemName: "lock.fill")
                .font(.system(size: 44))
                .foregroundStyle(.tint)

            Text("OneVault Locked")
                .font(.title2.bold())

            if !email.isEmpty {
                Text(email)
                    .font(.subheadline)
                    .foregroundStyle(.secondary)
            }

            VStack(spacing: 12) {
                SecureField("Master Password", text: $masterPassword)
                    .textFieldStyle(.roundedBorder)
                    .onSubmit {
                        viewModel.unlockWithPassword(
                            masterPassword: masterPassword,
                            explicitSecretKey: showSecretKeyInput ? manualSecretKey : nil
                        )
                    }

                if showSecretKeyInput {
                    TextField("Secret Key (A3-XXXXXXXX-...)", text: $manualSecretKey)
                        .font(.system(.body, design: .monospaced))
                        .textFieldStyle(.roundedBorder)
                }
            }
            .frame(maxWidth: 360)

            HStack(spacing: 12) {
                Button {
                    viewModel.unlockWithBiometrics()
                } label: {
                    Label("Biometric Unlock", systemImage: "touchid")
                }
                .buttonStyle(.bordered)

                Button("Unlock") {
                    viewModel.unlockWithPassword(
                        masterPassword: masterPassword,
                        explicitSecretKey: showSecretKeyInput ? manualSecretKey : nil
                    )
                }
                .buttonStyle(.borderedProminent)
                .disabled(masterPassword.isEmpty)
            }

            Button(showSecretKeyInput ? "Use Device Keychain Secret Key" : "Enter Secret Key Manually") {
                showSecretKeyInput.toggle()
            }
            .font(.caption)
            .buttonStyle(.plain)
            .foregroundStyle(.secondary)
        }
        .padding(32)
    }
}
