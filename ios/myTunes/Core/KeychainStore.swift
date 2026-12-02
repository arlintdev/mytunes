//
//  KeychainStore.swift
//  myTunes
//
//  Tokens live in the Keychain, never in UserDefaults. The server URL is not a
//  secret and lives in UserDefaults alongside it.
//
//  The same item is written either plainly (readable as soon as the device has
//  been unlocked once) or behind an access control that the Keychain itself
//  enforces, when the user has turned on biometric unlock. Nothing new is
//  stored for the biometric feature: it is the existing item, with an ACL.
//

import Foundation
import LocalAuthentication
import OSLog
import Security

private let log = Logger(subsystem: "dev.notdone.mytunes", category: "keychain")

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

/// How the credential item is guarded.
enum CredentialProtection: Sendable, Equatable {
    /// Readable by this app whenever the device has been unlocked once since
    /// boot. No user interaction, so a background token rotation always works.
    case afterFirstUnlock
    /// Readable only after the Keychain has satisfied itself that the device
    /// owner is present — Face ID, Touch ID, or the device passcode.
    case userPresence
}

/// Thin, synchronous wrapper over the Keychain. Scoped per server URL so
/// switching servers does not resurrect the previous server's tokens.
struct KeychainStore: Sendable {
    let service: String
    /// Resolved at every write rather than captured once, so flipping the
    /// setting mid-session cannot leave the next token rotation writing the
    /// item back without its access control.
    private let protectionProvider: @Sendable () -> CredentialProtection

    init(
        service: String = "dev.notdone.mytunes.credentials",
        protection: @escaping @Sendable () -> CredentialProtection = { BiometricLock.keychainProtection }
    ) {
        self.service = service
        self.protectionProvider = protection
    }

    private func account(for serverURL: URL) -> String {
        serverURL.absoluteString
    }

    private func baseQuery(for serverURL: URL) -> [String: Any] {
        [
            kSecClass as String: kSecClassGenericPassword,
            kSecAttrService as String: service,
            kSecAttrAccount as String: account(for: serverURL),
        ]
    }

    // MARK: Write

    @discardableResult
    func save(_ credentials: StoredCredentials, for serverURL: URL) -> Bool {
        guard let data = try? JSONEncoder().encode(credentials) else { return false }
        return write(data, for: serverURL, protection: protectionProvider())
    }

    /// Re-writes the existing item under a different protection. Used by the
    /// settings toggle; the secret itself does not change.
    @discardableResult
    func reprotect(
        _ credentials: StoredCredentials,
        for serverURL: URL,
        as protection: CredentialProtection
    ) -> Bool {
        guard let data = try? JSONEncoder().encode(credentials) else { return false }
        return write(data, for: serverURL, protection: protection)
    }

    private func write(_ data: Data, for serverURL: URL, protection: CredentialProtection) -> Bool {
        // Delete-then-add rather than SecItemUpdate: updating an item that
        // carries an access control would itself demand authentication, and a
        // token rotation must never put a Face ID sheet on screen. Deleting and
        // adding do not.
        SecItemDelete(baseQuery(for: serverURL) as CFDictionary)

        var attributes = baseQuery(for: serverURL)
        attributes[kSecValueData as String] = data

        switch protection {
        case .afterFirstUnlock:
            attributes[kSecAttrAccessible as String] = kSecAttrAccessibleAfterFirstUnlock
        case .userPresence:
            // `.userPresence` rather than `.biometryCurrentSet`: see
            // BiometricLock.swift for the reasoning. It requires the device to
            // be unlocked, hence WhenUnlockedThisDeviceOnly; tokens have no
            // business syncing to another device anyway.
            var error: Unmanaged<CFError>?
            guard let access = SecAccessControlCreateWithFlags(
                nil,
                kSecAttrAccessibleWhenUnlockedThisDeviceOnly,
                .userPresence,
                &error
            ) else {
                log.error("Could not build an access control; storing unprotected")
                attributes[kSecAttrAccessible as String] = kSecAttrAccessibleAfterFirstUnlock
                break
            }
            attributes[kSecAttrAccessControl as String] = access
        }

        let status = SecItemAdd(attributes as CFDictionary, nil)
        if status != errSecSuccess {
            // The realistic failure is a protected write while the device is
            // locked. The caller keeps the pair in memory and re-persists.
            log.error("Keychain write failed: \(status)")
            return false
        }
        return true
    }

    // MARK: Read

    /// Reads without ever putting authentication UI on screen. A protected item
    /// therefore comes back as `nil` here, by design: the unlock flow is the
    /// only way to it.
    func load(for serverURL: URL) -> StoredCredentials? {
        var query = baseQuery(for: serverURL)
        query[kSecReturnData as String] = true
        query[kSecMatchLimit as String] = kSecMatchLimitOne
        query[kSecUseAuthenticationUI as String] = kSecUseAuthenticationUISkip
        return decode(matching: query)
    }

    /// Reads a protected item using an `LAContext` that has *already* evaluated
    /// successfully, so the Keychain reuses that evaluation instead of putting
    /// up a second prompt.
    func load(for serverURL: URL, authenticatedBy context: LAContext) -> StoredCredentials? {
        var query = baseQuery(for: serverURL)
        query[kSecReturnData as String] = true
        query[kSecMatchLimit as String] = kSecMatchLimitOne
        query[kSecUseAuthenticationContext as String] = context
        return decode(matching: query)
    }

    private func decode(matching query: [String: Any]) -> StoredCredentials? {
        var item: CFTypeRef?
        let status = SecItemCopyMatching(query as CFDictionary, &item)
        guard status == errSecSuccess, let data = item as? Data else {
            if status != errSecItemNotFound && status != errSecInteractionNotAllowed {
                log.error("Keychain read failed: \(status)")
            }
            return nil
        }
        return try? JSONDecoder().decode(StoredCredentials.self, from: data)
    }

    /// Whether an item exists at all, without reading it. Lets the app know a
    /// locked session is waiting even though `load` cannot see into it.
    func hasItem(for serverURL: URL) -> Bool {
        var query = baseQuery(for: serverURL)
        query[kSecMatchLimit as String] = kSecMatchLimitOne
        query[kSecReturnAttributes as String] = true
        query[kSecUseAuthenticationUI as String] = kSecUseAuthenticationUISkip
        var item: CFTypeRef?
        let status = SecItemCopyMatching(query as CFDictionary, &item)
        // `errSecInteractionNotAllowed` is the protected-and-present answer.
        return status == errSecSuccess || status == errSecInteractionNotAllowed
    }

    func delete(for serverURL: URL) {
        SecItemDelete(baseQuery(for: serverURL) as CFDictionary)
    }
}
