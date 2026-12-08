import CloudWindowKit
import SwiftUI
import UIKit

/// Bridges native iOS keyboard input (including Chinese Pinyin `markedTextRange` IME, Dictation, and Long-Press Paste)
/// AND Apple Passwords / 1Password system AutoFill (`.username` + `.password` `UITextContentType`) into CloudWindow.
///
/// Any credential injected by the iOS system Password Manager sheet is immediately forwarded to the
/// `onAutofillCredentialsPicked` closure (which encrypts it with the target browser's one-time X25519 key)
/// and wiped from the local `UITextField` buffers.
struct AutofillKeyboardBridge: UIViewRepresentable {
    let focusedInput: FocusedInputMetadata?
    @Binding var forceKeyboardFocus: Bool
    @Binding var triggerPasswordAutofill: Bool

    let onCommittedText: (String) -> Void
    let onSpecialKey: (String) -> Void
    let onAutofillCredentialsPicked: (_ username: String, _ password: String, _ otp: String?) -> Void

    func makeCoordinator() -> Coordinator {
        Coordinator(parent: self)
    }

    func makeUIView(context: Context) -> UIView {
        let container = UIView(frame: CGRect(x: 0, y: 0, width: 1, height: 1))

        let generalField = BackspaceAwareTextField()
        generalField.delegate = context.coordinator
        generalField.autocorrectionType = .no
        generalField.autocapitalizationType = .none
        generalField.onEmptyBackspace = { [weak coordinator = context.coordinator] in
            coordinator?.parent.onSpecialKey("Backspace")
        }
        generalField.addTarget(context.coordinator, action: #selector(Coordinator.generalEditingChanged(_:)), for: .editingChanged)

        // Paired username + password fields recognized by iOS system AutoFill (Apple Passwords & 1Password)
        let userField = UITextField()
        userField.textContentType = .username
        userField.autocapitalizationType = .none
        userField.autocorrectionType = .no

        let passField = UITextField()
        passField.textContentType = .password
        passField.isSecureTextEntry = true
        passField.addTarget(context.coordinator, action: #selector(Coordinator.autofillFieldsChanged), for: .editingChanged)

        let otpField = UITextField()
        otpField.textContentType = .oneTimeCode
        otpField.keyboardType = .numberPad

        container.addSubview(generalField)
        container.addSubview(userField)
        container.addSubview(passField)
        container.addSubview(otpField)

        context.coordinator.generalField = generalField
        context.coordinator.usernameField = userField
        context.coordinator.passwordField = passField
        context.coordinator.otpField = otpField

        return container
    }

    func updateUIView(_ uiView: UIView, context: Context) {
        context.coordinator.parent = self
        guard let generalField = context.coordinator.generalField,
              let passField = context.coordinator.passwordField else { return }

        if triggerPasswordAutofill {
            DispatchQueue.main.async {
                self.triggerPasswordAutofill = false
                passField.becomeFirstResponder()
            }
            return
        }

        if forceKeyboardFocus {
            DispatchQueue.main.async {
                self.forceKeyboardFocus = false
                generalField.becomeFirstResponder()
            }
            return
        }

        // Auto-pop matching native keyboard when remote DOM focuses an input
        if let meta = focusedInput {
            let desiredType = mapKeyboardType(meta.inputType)
            if generalField.keyboardType != desiredType {
                generalField.keyboardType = desiredType
                generalField.reloadInputViews()
            }
            if meta.inputType == "password" {
                if !passField.isFirstResponder {
                    passField.becomeFirstResponder()
                }
            } else if !generalField.isFirstResponder {
                generalField.becomeFirstResponder()
            }
        }
    }

    private func mapKeyboardType(_ remoteType: String) -> UIKeyboardType {
        switch remoteType {
        case "email": return .emailAddress
        case "url": return .URL
        case "tel": return .phonePad
        case "number", "otp": return .numberPad
        default: return .default
        }
    }

    final class Coordinator: NSObject, UITextFieldDelegate {
        var parent: AutofillKeyboardBridge
        weak var generalField: BackspaceAwareTextField?
        weak var usernameField: UITextField?
        weak var passwordField: UITextField?
        weak var otpField: UITextField?

        init(parent: AutofillKeyboardBridge) {
            self.parent = parent
        }

        @objc func generalEditingChanged(_ sender: UITextField) {
            // Wait until Chinese/Japanese IME composition (`markedTextRange`) finishes committing!
            guard sender.markedTextRange == nil else { return }
            guard let committed = sender.text, !committed.isEmpty else { return }
            sender.text = ""
            parent.onCommittedText(committed)
        }

        @objc func autofillFieldsChanged() {
            guard let passField = passwordField,
                  let password = passField.text,
                  !password.isEmpty else { return }

            let username = usernameField?.text ?? ""
            let otp = otpField?.text

            // Immediately wipe plaintext credentials from UIKit text buffers
            usernameField?.text = ""
            passField.text = ""
            otpField?.text = ""
            passField.resignFirstResponder()

            parent.onAutofillCredentialsPicked(username, password, (otp?.isEmpty == false) ? otp : nil)
        }

        func textFieldShouldReturn(_ textField: UITextField) -> Bool {
            parent.onSpecialKey("Enter")
            return false
        }
    }
}

final class BackspaceAwareTextField: UITextField {
    var onEmptyBackspace: (() -> Void)?

    override func deleteBackward() {
        let wasEmpty = (text ?? "").isEmpty
        super.deleteBackward()
        if wasEmpty {
            onEmptyBackspace?()
        }
    }
}
