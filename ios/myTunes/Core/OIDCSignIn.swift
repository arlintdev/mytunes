//
//  OIDCSignIn.swift
//  myTunes
//
//  The app's half of signing in through an OIDC provider (docs/API.md §15).
//
//  The app never talks to the identity provider. It opens myTunes's own
//  `/auth/oidc/{name}/start` in the system authentication browser, and myTunes
//  — which holds the client secret — does everything with the provider. What
//  comes back to the app is a `mytunes://auth/callback?code=…` one-time code,
//  exchanged together with a PKCE verifier for an ordinary session.
//
//  The PKCE verifier is the part worth understanding. Any app can register the
//  `mytunes://` scheme, so the one-time code might be delivered to someone
//  else. It is worthless to them without the verifier, which is generated here,
//  kept in memory for the length of one sign-in, and never leaves this process
//  until the exchange request.
//

import CryptoKit
import Foundation
import Security

enum OIDCSignIn {

    /// The scheme the server redirects back to. Fixed, and on the server's
    /// allowlist; the system browser hands the redirect straight to this app
    /// without it needing to be registered as a URL type.
    static let callbackScheme = "mytunes"
    static let callbackURL = "mytunes://auth/callback"

    /// A fresh PKCE pair for one sign-in.
    struct PKCE: Sendable {
        /// 43 characters of base64url, from 32 random bytes — the minimum RFC
        /// 7636 allows, and as much entropy as SHA-256 can carry anyway.
        let verifier: String
        /// base64url(SHA-256(verifier)), no padding: what the server stores.
        let challenge: String

        init() {
            var bytes = [UInt8](repeating: 0, count: 32)
            let status = SecRandomCopyBytes(kSecRandomDefault, bytes.count, &bytes)
            // SecRandomCopyBytes does not fail in practice. If it ever did, a
            // predictable verifier would be worse than no sign-in, so crash.
            precondition(status == errSecSuccess, "No secure randomness available")
            verifier = Data(bytes).base64URLEncoded
            challenge = Self.challenge(for: verifier)
        }

        init(verifier: String) {
            self.verifier = verifier
            challenge = Self.challenge(for: verifier)
        }

        static func challenge(for verifier: String) -> String {
            Data(SHA256.hash(data: Data(verifier.utf8))).base64URLEncoded
        }
    }

    /// Where to send the authentication browser to start signing in.
    static func startURL(server: URL, provider: String, pkce: PKCE) -> URL {
        server.apiBase
            .appending(path: "auth/oidc/\(provider)/start")
            .appending(queryItems: [
                URLQueryItem(name: "code_challenge", value: pkce.challenge),
                URLQueryItem(name: "code_challenge_method", value: "S256"),
                URLQueryItem(name: "redirect_uri", value: callbackURL),
            ])
    }

    /// What the server sent the browser back with.
    enum Outcome: Equatable, Sendable {
        case code(String)
        /// The person backed out. Not an error worth a red message.
        case cancelled
        /// Anything else, with the server's own sentence for it — which, for
        /// `no_account`, tells the person to ask whoever runs the server.
        case failed(code: String, message: String)
    }

    /// Reads the `mytunes://auth/callback?…` the browser came back to.
    static func outcome(of url: URL) -> Outcome {
        let items = URLComponents(url: url, resolvingAgainstBaseURL: false)?.queryItems ?? []
        let value = { (name: String) in items.first { $0.name == name }?.value }

        if let error = value("error") {
            if error == "cancelled" { return .cancelled }
            let message = value("error_description")
                .flatMap { $0.isEmpty ? nil : $0 }
                ?? "Signing in did not work. Try again."
            return .failed(code: error, message: message)
        }
        if let code = value("code"), !code.isEmpty {
            return .code(code)
        }
        return .failed(code: "malformed", message: "The server sent back something this app does not understand.")
    }
}

extension Data {
    /// base64url without padding, as PKCE and JWTs use it.
    var base64URLEncoded: String {
        base64EncodedString()
            .replacingOccurrences(of: "+", with: "-")
            .replacingOccurrences(of: "/", with: "_")
            .replacingOccurrences(of: "=", with: "")
    }
}
