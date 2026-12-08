import AuthenticationServices
import Foundation

/// Synchronizes non-secret `ItemOverview` domain/username hints into Apple's `ASCredentialIdentityStore`
/// so Safari and native iOS/macOS apps display instant inline Touch ID / Face ID QuickType suggestions.
public actor AutoFillIndexCoordinator {
    public static let shared = AutoFillIndexCoordinator()

    public func rebuildIndex(from items: [FfiItemSummary], privacyAllowQuickType: Bool) async {
        let store = ASCredentialIdentityStore.shared
        let state = await store.state()
        guard state.isEnabled else { return }

        guard privacyAllowQuickType else {
            try? await store.removeAllCredentialIdentities()
            return
        }

        var identities: [ASPasswordCredentialIdentity] = []
        for item in items where !item.isDeleted && item.category == "login" {
            let username = item.subtitle.isEmpty ? item.title : item.subtitle

            for rawURL in item.urls where !rawURL.isEmpty {
                let serviceId = ASCredentialServiceIdentifier(
                    identifier: rawURL,
                    type: rawURL.contains("://") ? .URL : .domain
                )
                let identity = ASPasswordCredentialIdentity(
                    serviceIdentifier: serviceId,
                    user: username,
                    recordIdentifier: item.id
                )
                identity.rank = item.favorite ? 10 : 1
                identities.append(identity)
            }
        }

        try? await store.replaceCredentialIdentities(with: identities)
    }
}
