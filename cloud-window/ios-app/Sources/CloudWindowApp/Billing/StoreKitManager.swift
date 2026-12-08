import Foundation
import Observation
import StoreKit

/// StoreKit 2 In-App Purchase Manager (App Store Guideline 3.1.1 compliant).
/// - `com.cloudwindow.pro.lifetime`: Non-Consumable ($9.99 once after trial) unlocking unlimited agent browsers & Use My Network.
/// - `com.cloudwindow.credits.300m`: Consumable prepaid 300-minute pack for hosted cloud browsers.
@Observable
@MainActor
final class StoreKitManager {
    static let proLifetimeProductId = "com.cloudwindow.pro.lifetime"
    static let hostedMinutes300ProductId = "com.cloudwindow.credits.300m"

    private(set) var products: [Product] = []
    private(set) var isProUnlocked = false

    func loadProducts() async {
        do {
            products = try await Product.products(for: [
                Self.proLifetimeProductId,
                Self.hostedMinutes300ProductId
            ])
            await refreshEntitlements()
        } catch {
            // Keep free tier active (1 browser + 1 phone) when offline
        }
    }

    func purchase(_ product: Product) async throws -> Bool {
        let result = try await product.purchase()
        switch result {
        case .success(let verification):
            if case .verified(let transaction) = verification {
                await transaction.finish()
                await refreshEntitlements()
                return true
            }
            return false
        case .userCancelled, .pending:
            return false
        @unknown default:
            return false
        }
    }

    func refreshEntitlements() async {
        for await result in Transaction.currentEntitlements {
            if case .verified(let transaction) = result,
               transaction.productID == Self.proLifetimeProductId {
                isProUnlocked = true
                return
            }
        }
    }
}
