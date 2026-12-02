//
//  KeychainStore.swift
//  myTunes
//
//  Tokens live in the Keychain, never in UserDefaults. The server URL is not a
//  secret and lives in UserDefaults alongside it.
//

import Foundation
import Security

/// What we persist between launches: the rotating token pair plus enough of the
/// user to render the UI before `/me` comes back.
struct StoredCredentials: Codable, Sendable, Equatable {
    var accessToken: String
    var refreshToken: String
    /// Absolute expiry of `accessToken`, derived from `expires_in` at issue time.
    var accessExpiresAt: Date
    var user: User

    var isAccessTokenFresh: Bool {
        // Treat a token inside its last 30s as already stale; cheaper than
        // eating a guaranteed 401.
        accessExpiresAt.timeIntervalSinceNow > 30
    }

    init(session: AuthSession, issuedAt: Date = .now) {
        accessToken = session.accessToken
        refreshToken = session.refreshToken
        accessExpiresAt = issuedAt.addingTimeInterval(TimeInterval(session.expiresIn))
        user = session.user
    }
}

extension User: @retroactive Equatable {
    static func == (lhs: User, rhs: User) -> Bool {
        lhs.id == rhs.id && lhs.username == rhs.username
            && lhs.displayName == rhs.displayName && lhs.isAdmin == rhs.isAdmin
    }
}

/// Thin, synchronous wrapper over the Keychain. Scoped per server URL so
/// switching servers does not resurrect the previous server's tokens.
struct KeychainStore: Sendable {
    let service: String

    init(service: String = "dev.notdone.mytunes.credentials") {
        self.service = service
    }

    private func account(for serverURL: URL) -> String {
        serverURL.absoluteString
    }

    func save(_ credentials: StoredCredentials, for serverURL: URL) {
        guard let data = try? JSONEncoder().encode(credentials) else { return }
        let account = account(for: serverURL)
        let query: [String: Any] = [
            kSecClass as String: kSecClassGenericPassword,
            kSecAttrService as String: service,
            kSecAttrAccount as String: account,
        ]
        let attributes: [String: Any] = [
            kSecValueData as String: data,
            kSecAttrAccessible as String: kSecAttrAccessibleAfterFirstUnlock,
        ]
        let status = SecItemUpdate(query as CFDictionary, attributes as CFDictionary)
        if status == errSecItemNotFound {
            var insert = query
            insert[kSecValueData as String] = data
            insert[kSecAttrAccessible as String] = kSecAttrAccessibleAfterFirstUnlock
            SecItemAdd(insert as CFDictionary, nil)
        }
    }

    func load(for serverURL: URL) -> StoredCredentials? {
        let query: [String: Any] = [
            kSecClass as String: kSecClassGenericPassword,
            kSecAttrService as String: service,
            kSecAttrAccount as String: account(for: serverURL),
            kSecReturnData as String: true,
            kSecMatchLimit as String: kSecMatchLimitOne,
        ]
        var item: CFTypeRef?
        guard SecItemCopyMatching(query as CFDictionary, &item) == errSecSuccess,
              let data = item as? Data
        else { return nil }
        return try? JSONDecoder().decode(StoredCredentials.self, from: data)
    }

    func delete(for serverURL: URL) {
        let query: [String: Any] = [
            kSecClass as String: kSecClassGenericPassword,
            kSecAttrService as String: service,
            kSecAttrAccount as String: account(for: serverURL),
        ]
        SecItemDelete(query as CFDictionary)
    }
}
