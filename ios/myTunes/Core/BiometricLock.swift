//
//  BiometricLock.swift
//  myTunes
//
//  Face ID / Touch ID unlock for a returning user, so coming back to the app
//  does not mean typing a long password on a phone keyboard.
//
//  What this does and does not do:
//
//  * It stores nothing new. The password is never persisted anywhere, and the
//    token pair stays in the one Keychain item it always lived in. Turning the
//    feature on re-writes that item with an access control; turning it off
//    re-writes it without one.
//  * The Keychain itself is the gate, not the UI. With the access control in
//    place, a read without a satisfied `LAContext` returns nothing — so a
//    jailbroken file read, a debugger, or a bug in our own view layer cannot
//    get at the tokens by skipping the prompt.
//  * `LocalAuthentication` is still used explicitly, both to put a sensible
//    reason string on screen and to decide what to fall back to. The evaluated
//    context is then handed to the Keychain read, which is why the user sees
//    one prompt rather than two.
//
//  Why `.userPresence` and not `kSecAccessControlBiometryCurrentSet`:
//
//  `.biometryCurrentSet` invalidates the item the moment the enrolled set
//  changes — a new fingerprint, a re-enrolled face. The stored refresh token
//  would be destroyed and the user would be back to typing the password, which
//  is the exact misery this feature exists to remove. It also offers no
//  passcode route, and a passcode fallback is required here. `.userPresence`
//  means "biometry, or the device passcode", survives re-enrolment, and is the
//  right trade for a music library. A banking app should choose differently.
//

import Foundation
import LocalAuthentication
import OSLog

private let log = Logger(subsystem: "dev.notdone.mytunes", category: "biometrics")

enum BiometricLock {

    // MARK: Preference

    private static let enabledKey = "dev.notdone.mytunes.biometricUnlock"

    /// Opt-in. Off until the user turns it on in Settings.
    static var isEnabled: Bool {
        get { UserDefaults.standard.bool(forKey: enabledKey) }
        set { UserDefaults.standard.set(newValue, forKey: enabledKey) }
    }

    /// The protection the credential item should be written under right now.
    static var keychainProtection: CredentialProtection {
        isEnabled ? .userPresence : .afterFirstUnlock
    }

    // MARK: Availability

    enum Availability: Equatable, Sendable {
        case faceID
        case touchID
        case opticID
        /// No biometrics (or none enrolled) but the device has a passcode.
        case passcodeOnly
        /// Nothing to evaluate against: no biometrics and no passcode.
        case unavailable

        var isBiometric: Bool {
            switch self {
            case .faceID, .touchID, .opticID: true
            case .passcodeOnly, .unavailable: false
            }
        }

        /// What to call it in the UI.
        var label: String {
            switch self {
            case .faceID: "Face ID"
            case .touchID: "Touch ID"
            case .opticID: "Optic ID"
            case .passcodeOnly: "Passcode"
            case .unavailable: "Unavailable"
            }
        }

        var symbol: String {
            switch self {
            case .faceID: "faceid"
            case .touchID: "touchid"
            case .opticID: "opticid"
            case .passcodeOnly: "lock.shield"
            case .unavailable: "lock.slash"
            }
        }
    }

    /// What this device can actually do. Checked every time rather than cached:
    /// the user can enrol a face or set a passcode while the app is running.
    static func availability() -> Availability {
        let context = LAContext()
        var error: NSError?
        if context.canEvaluatePolicy(.deviceOwnerAuthenticationWithBiometrics, error: &error) {
            switch context.biometryType {
            case .faceID: return .faceID
            case .touchID: return .touchID
            case .opticID: return .opticID
            default: return .passcodeOnly
            }
        }
        // Not available, or available but not enrolled: a passcode still works.
        if LAContext().canEvaluatePolicy(.deviceOwnerAuthentication, error: nil) {
            if let error { log.notice("Biometrics unusable (\(error.code)); passcode only") }
            return .passcodeOnly
        }
        return .unavailable
    }

    // MARK: Unlocking

    enum UnlockOutcome: Sendable {
        case unlocked(StoredCredentials)
        /// Authentication succeeded but there was nothing stored to unlock, or
        /// the item had gone (re-enrolment, a wiped Keychain).
        case nothingStored
        /// The user tapped Cancel, or chose to use the password instead.
        case cancelled
        /// Authentication is impossible on this device, or failed outright.
        /// The caller falls back to the password form.
        case failed(String)
    }

    /// Evaluates the policy and, on success, reads the protected credential
    /// item with the very same context so no second prompt appears.
    ///
    /// `.deviceOwnerAuthentication` is the policy that falls back to the device
    /// passcode by itself when biometry is unavailable, unenrolled, locked out
    /// after too many failures, or simply fails. The password form is the last
    /// fallback, and it is what the caller does with `.failed` / `.cancelled`.
    static func unlockCredentials(
        from store: KeychainStore,
        serverURL: URL,
        reason: String = "Unlock your myTunes library"
    ) async -> UnlockOutcome {
        let context = LAContext()
        context.localizedFallbackTitle = "Use Passcode"
        context.localizedCancelTitle = "Use Password"

        var availabilityError: NSError?
        guard context.canEvaluatePolicy(.deviceOwnerAuthentication, error: &availabilityError) else {
            let message = availabilityError?.localizedDescription
                ?? "This device cannot verify who you are."
            log.notice("Cannot evaluate: \(message, privacy: .public)")
            return .failed(message)
        }

        do {
            let ok = try await context.evaluatePolicy(
                .deviceOwnerAuthentication,
                localizedReason: reason
            )
            guard ok else { return .failed("Authentication did not succeed.") }
        } catch let error as LAError {
            switch error.code {
            case .userCancel, .appCancel, .systemCancel, .userFallback:
                return .cancelled
            default:
                log.notice("Evaluation failed: \(error.code.rawValue)")
                return .failed(error.localizedDescription)
            }
        } catch {
            return .failed(error.localizedDescription)
        }

        // Authenticated. The Keychain read reuses this context, so the ACL is
        // satisfied without a second sheet.
        if let credentials = store.load(for: serverURL, authenticatedBy: context) {
            return .unlocked(credentials)
        }
        // The context was good but the item was not there. Fall back to a
        // plain read in case the item is the unprotected kind (the user turned
        // the setting on but the item has not been re-written yet).
        if let credentials = store.load(for: serverURL) {
            return .unlocked(credentials)
        }
        return .nothingStored
    }
}
