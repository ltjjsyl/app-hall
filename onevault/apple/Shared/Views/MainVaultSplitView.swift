import SwiftUI
import UniformTypeIdentifiers

@available(macOS 14.0, iOS 17.0, *)
struct MainVaultSplitView: View {
    @Bindable var viewModel: AppViewModel
    @State private var showingNewItemSheet = false
    @State private var showingWatchtowerSheet = false
    @State private var showingImporter = false

    var body: some View {
        NavigationSplitView {
            List {
                Section("Vaults") {
                    Button {
                        viewModel.selectedVaultId = nil
                        viewModel.selectedCategory = nil
                    } label: {
                        Label("All Items", systemImage: "square.grid.2x2.fill")
                    }
                    ForEach(viewModel.vaults, id: \.id) { vault in
                        Button {
                            viewModel.selectedVaultId = vault.id
                        } label: {
                            Label(vault.name, systemImage: vault.icon)
                        }
                    }
                }

                Section("Categories") {
                    Button { viewModel.selectedCategory = "login" } label: {
                        Label("Logins", systemImage: "person.badge.key.fill")
                    }
                    Button { viewModel.selectedCategory = "secure_note" } label: {
                        Label("Secure Notes", systemImage: "doc.text.fill")
                    }
                    Button { viewModel.selectedCategory = "api_credential" } label: {
                        Label("API Credentials", systemImage: "terminal.fill")
                    }
                }

                Section("Security") {
                    Button {
                        viewModel.runWatchtowerAudit()
                        showingWatchtowerSheet = true
                    } label: {
                        Label("Watchtower Audit", systemImage: "checkmark.shield.fill")
                    }
                    Button {
                        showingImporter = true
                    } label: {
                        Label("Import 1Password (.1pux)", systemImage: "square.and.arrow.down")
                    }
                }
            }
            .navigationTitle("OneVault")
            .toolbar {
                ToolbarItem {
                    Button {
                        viewModel.lockVault()
                    } label: {
                        Image(systemName: "lock.fill")
                    }
                    .help("Lock Vault")
                }
            }
        } content: {
            List(viewModel.items, id: \.id, selection: $viewModel.selectedItemId) { item in
                VStack(alignment: .leading, spacing: 4) {
                    HStack {
                        Text(item.title)
                            .font(.headline)
                        Spacer()
                        if item.hasTotp {
                            Image(systemName: "clock.badge.checkmark")
                                .font(.caption)
                                .foregroundStyle(.secondary)
                        }
                        if item.favorite {
                            Image(systemName: "star.fill")
                                .font(.caption)
                                .foregroundStyle(.yellow)
                        }
                    }
                    if !item.subtitle.isEmpty {
                        Text(item.subtitle)
                            .font(.subheadline)
                            .foregroundStyle(.secondary)
                            .lineLimit(1)
                    }
                }
                .padding(.vertical, 2)
            }
            .searchable(text: $viewModel.searchQuery, prompt: "Search titles, domains, tags...")
            .navigationTitle("Items (\(viewModel.items.count))")
            .toolbar {
                ToolbarItem(placement: .primaryAction) {
                    Button {
                        showingNewItemSheet = true
                    } label: {
                        Label("New Item", systemImage: "plus")
                    }
                }
            }
        } detail: {
            if let detail = viewModel.selectedItemDetail {
                ItemDetailPane(detail: detail, liveTotp: viewModel.liveTotp, viewModel: viewModel)
            } else {
                ContentUnavailableView(
                    "Select an Item",
                    systemImage: "lock.shield",
                    description: Text("Item details remain AES-256-GCM encrypted on disk until selected.")
                )
            }
        }
        .sheet(isPresented: $showingNewItemSheet) {
            if let defaultVaultId = viewModel.selectedVaultId ?? viewModel.vaults.first?.id {
                LoginItemEditorSheet(vaultId: defaultVaultId, viewModel: viewModel)
            }
        }
        .sheet(isPresented: $showingWatchtowerSheet) {
            if let report = viewModel.watchtowerReport {
                WatchtowerReportSheet(report: report)
            }
        }
        .fileImporter(isPresented: $showingImporter, allowedContentTypes: [.data, .zip]) { result in
            if case .success(let url) = result {
                viewModel.import1PuxArchive(url: url)
            }
        }
    }
}

@available(macOS 14.0, iOS 17.0, *)
struct ItemDetailPane: View {
    let detail: FfiItemDetail
    let liveTotp: FfiTotpCode?
    @Bindable var viewModel: AppViewModel
    @State private var revealPassword = false

    var body: some View {
        ScrollView {
            VStack(alignment: .leading, spacing: 20) {
                HStack {
                    VStack(alignment: .leading, spacing: 4) {
                        Text(detail.summary.title)
                            .font(.largeTitle.bold())
                        Text("Revision \(detail.summary.revision)")
                            .font(.caption)
                            .foregroundStyle(.secondary)
                    }
                    Spacer()
                    Button(role: .destructive) {
                        viewModel.deleteItem(id: detail.summary.id)
                    } label: {
                        Label("Delete", systemImage: "trash")
                    }
                }

                GroupBox("Credentials") {
                    VStack(alignment: .leading, spacing: 14) {
                        if let username = detail.username, !username.isEmpty {
                            HStack {
                                VStack(alignment: .leading) {
                                    Text("Username").font(.caption).foregroundStyle(.secondary)
                                    Text(username).textSelection(.enabled)
                                }
                                Spacer()
                                Button("Copy") {
                                    viewModel.copyConcealed(username, label: "Username")
                                }
                            }
                        }

                        if let password = detail.password, !password.isEmpty {
                            Divider()
                            HStack {
                                VStack(alignment: .leading) {
                                    Text("Password").font(.caption).foregroundStyle(.secondary)
                                    Text(revealPassword ? password : String(repeating: "•", count: 16))
                                        .font(.system(.body, design: .monospaced))
                                }
                                Spacer()
                                Button(revealPassword ? "Hide" : "Reveal") {
                                    revealPassword.toggle()
                                }
                                Button("Copy") {
                                    viewModel.copyConcealed(password, label: "Password")
                                }
                                .buttonStyle(.borderedProminent)
                            }
                        }

                        if let totp = liveTotp {
                            Divider()
                            HStack {
                                VStack(alignment: .leading) {
                                    Text("One-Time Password (TOTP)")
                                        .font(.caption)
                                        .foregroundStyle(.secondary)
                                    Text(totp.code)
                                        .font(.system(.title2, design: .monospaced).bold())
                                }
                                Spacer()
                                Text("\(totp.remainingSeconds)s")
                                    .font(.caption.monospacedDigit())
                                    .foregroundStyle(totp.remainingSeconds <= 5 ? .red : .secondary)
                                Button("Copy 2FA") {
                                    viewModel.copyConcealed(totp.code, label: "TOTP")
                                }
                            }
                        }
                    }
                    .padding(8)
                }

                if !detail.summary.urls.isEmpty {
                    GroupBox("Websites") {
                        VStack(alignment: .leading, spacing: 8) {
                            ForEach(detail.summary.urls, id: \.self) { rawURL in
                                Text(rawURL)
                                    .font(.callout)
                                    .foregroundStyle(.tint)
                            }
                        }
                        .frame(maxWidth: .infinity, alignment: .leading)
                        .padding(8)
                    }
                }

                if !detail.notes.isEmpty {
                    GroupBox("Secure Notes") {
                        Text(detail.notes)
                            .frame(maxWidth: .infinity, alignment: .leading)
                            .padding(8)
                            .textSelection(.enabled)
                    }
                }

                if !detail.passwordHistory.isEmpty {
                    GroupBox("Password History (\(detail.passwordHistory.count))") {
                        VStack(alignment: .leading, spacing: 6) {
                            ForEach(Array(detail.passwordHistory.enumerated()), id: \.offset) { _, entry in
                                HStack {
                                    Text(Date(timeIntervalSince1970: TimeInterval(entry.replacedAt)), style: .date)
                                        .font(.caption)
                                        .foregroundStyle(.secondary)
                                    Spacer()
                                    Button("Copy Old Password") {
                                        viewModel.copyConcealed(entry.password, label: "Historical Password")
                                    }
                                    .font(.caption)
                                }
                            }
                        }
                        .padding(8)
                    }
                }
            }
            .padding(24)
        }
    }
}

@available(macOS 14.0, iOS 17.0, *)
struct LoginItemEditorSheet: View {
    let vaultId: String
    @Bindable var viewModel: AppViewModel
    @Environment(\.dismiss) private var dismiss

    @State private var title = ""
    @State private var username = ""
    @State private var password = ""
    @State private var websiteURL = ""
    @State private var totpURI = ""
    @State private var notes = ""
    @State private var generatedEntropy: Double?

    var body: some View {
        NavigationStack {
            Form {
                Section("Login Info") {
                    TextField("Title (e.g. GitHub)", text: $title)
                    TextField("Username or Email", text: $username)
                    HStack {
                        TextField("Password", text: $password)
                            .font(.system(.body, design: .monospaced))
                        Button("Generate") {
                            if let gen = try? ffiGeneratePassword(
                                length: 22,
                                uppercase: true,
                                lowercase: true,
                                digits: true,
                                symbols: true
                            ) {
                                password = gen.value
                                generatedEntropy = gen.entropyBits
                            }
                        }
                    }
                    if let bits = generatedEntropy {
                        Text("Generated strength: \(Int(bits)) bits of entropy")
                            .font(.caption)
                            .foregroundStyle(.green)
                    }
                }

                Section("AutoFill & Two-Factor") {
                    TextField("Website URL (https://...)", text: $websiteURL)
                    TextField("TOTP Secret or otpauth:// URI", text: $totpURI)
                }

                Section("Notes") {
                    TextEditor(text: $notes)
                        .frame(minHeight: 80)
                }
            }
            .navigationTitle("New Login")
            .toolbar {
                ToolbarItem(placement: .cancellationAction) {
                    Button("Cancel") { dismiss() }
                }
                ToolbarItem(placement: .confirmationAction) {
                    Button("Save") {
                        let urls = websiteURL.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty
                            ? []
                            : [websiteURL.trimmingCharacters(in: .whitespacesAndNewlines)]
                        let totp = totpURI.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty
                            ? nil
                            : totpURI.trimmingCharacters(in: .whitespacesAndNewlines)
                        viewModel.saveLoginItem(
                            existingId: nil,
                            input: FfiLoginItemInput(
                                vaultId: vaultId,
                                title: title,
                                username: username,
                                password: password,
                                totpUri: totp,
                                urls: urls,
                                appIdentifiers: [],
                                notes: notes,
                                tags: [],
                                favorite: false
                            )
                        )
                        dismiss()
                    }
                    .disabled(title.isEmpty)
                }
            }
        }
        .frame(minWidth: 460, minHeight: 420)
    }
}

@available(macOS 14.0, iOS 17.0, *)
struct WatchtowerReportSheet: View {
    let report: FfiWatchtowerReport
    @Environment(\.dismiss) private var dismiss

    var body: some View {
        NavigationStack {
            List {
                Section("Security Score") {
                    HStack {
                        Text("\(report.overallScore) / 100")
                            .font(.largeTitle.bold())
                            .foregroundStyle(report.overallScore >= 80 ? .green : .orange)
                        Spacer()
                        VStack(alignment: .trailing) {
                            Text("Weak: \(report.weakPasswordCount)")
                            Text("Reused: \(report.reusedPasswordCount)")
                            Text("Missing 2FA: \(report.missing2faCount)")
                        }
                        .font(.caption)
                    }
                }

                Section("Findings (\(report.findings.count))") {
                    ForEach(Array(report.findings.enumerated()), id: \.offset) { _, finding in
                        VStack(alignment: .leading, spacing: 4) {
                            HStack {
                                Text(finding.itemTitle).font(.headline)
                                Spacer()
                                Text(finding.severity)
                                    .font(.caption.bold())
                                    .foregroundStyle(finding.severity == "Critical" ? .red : .orange)
                            }
                            Text(finding.message)
                                .font(.caption)
                                .foregroundStyle(.secondary)
                        }
                    }
                }
            }
            .navigationTitle("Watchtower Security Audit")
            .toolbar {
                ToolbarItem(placement: .confirmationAction) {
                    Button("Done") { dismiss() }
                }
            }
        }
        .frame(minWidth: 480, minHeight: 420)
    }
}
