//
//  APIError.swift
//  myTunes
//
//  The error envelope from API.md section 7, plus the client-side failures that
//  never reach the wire.
//

import Foundation

/// `{ "error": { "code": "not_found", "message": "..." } }`
struct ServerErrorEnvelope: Codable, Sendable {
    struct Body: Codable, Sendable {
        var code: String
        var message: String
    }
    var error: Body
}

enum APIErrorCode: String, Sendable {
    case badRequest = "bad_request"
    case unauthorized
    case forbidden
    case notFound = "not_found"
    case conflict
    case rateLimited = "rate_limited"
    case providerUnavailable = "provider_unavailable"
    case internalError = "internal"
    /// Anything the server adds later.
    case unknown
}

enum APIError: Error, Sendable {
    /// A structured error the server returned.
    case server(status: Int, code: APIErrorCode, message: String)
    /// A non-2xx response the server did not describe in the contract's shape.
    case unexpectedStatus(Int)
    case transport(String)
    case decoding(String)
    case noServerConfigured
    case notAuthenticated
    /// Refreshing the access token failed; the user has to log in again.
    case sessionExpired
    case cancelled
    case unsupportedInMockMode(String)

    var code: APIErrorCode? {
        if case .server(_, let code, _) = self { return code }
        return nil
    }

    var isUnauthorized: Bool {
        switch self {
        case .server(let status, _, _): status == 401
        case .unexpectedStatus(let status): status == 401
        case .notAuthenticated, .sessionExpired: true
        default: false
        }
    }

    /// The server has no such thing — including no such *endpoint*, which is
    /// how an older server answers for a feature it predates. Whether the 404
    /// came with the JSON error envelope or without one is not a distinction
    /// worth making here.
    var isNotFound: Bool {
        switch self {
        case .server(let status, _, _): status == 404
        case .unexpectedStatus(let status): status == 404
        default: false
        }
    }

    /// The server has no such *endpoint*: an older server, answering for a
    /// feature it predates. Its router answers a bare 404 (or 405) with no
    /// error envelope, where a server that has the endpoint and no such
    /// song or artist answers with one.
    var isMissingEndpoint: Bool {
        if case .unexpectedStatus(let status) = self { return status == 404 || status == 405 }
        return false
    }

    /// `provider_unavailable` is distinct on purpose: search and requests can
    /// fail while the library stays perfectly playable, and the app should say
    /// so rather than appearing broken.
    var isProviderUnavailable: Bool { code == .providerUnavailable }
}

extension APIError: LocalizedError {
    var errorDescription: String? {
        switch self {
        case .server(_, let code, let message):
            switch code {
            case .unauthorized: "Your session has expired. Please sign in again."
            case .forbidden: "You do not have permission to do that."
            case .rateLimited: "Too many attempts. Wait a moment and try again."
            case .providerUnavailable:
                "The music provider is unavailable right now. Your library still works."
            case .internalError: "The server hit an internal error: \(message)"
            default: message
            }
        case .unexpectedStatus(let status):
            "The server returned an unexpected response (HTTP \(status))."
        case .transport(let detail):
            "Could not reach the server: \(detail)"
        case .decoding(let detail):
            "The server sent something this app could not read: \(detail)"
        case .noServerConfigured:
            "No myTunes server has been configured yet."
        case .notAuthenticated:
            "You are not signed in."
        case .sessionExpired:
            "Your session has expired. Please sign in again."
        case .cancelled:
            "Cancelled."
        case .unsupportedInMockMode(let what):
            "\(what) is not available in demo mode."
        }
    }
}
