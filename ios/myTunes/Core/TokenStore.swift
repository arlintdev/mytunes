//
//  TokenStore.swift
//  myTunes
//
//  Single-flight refresh.
//
//  The server rotates refresh tokens and treats a replayed one as theft: it
//  revokes every token on the account. The app fires several requests at once
//  on resume (library, artists, albums, playlists), so when the access token
//  has expired they all 401 at the same moment. If each of them refreshes with
//  the same stored refresh token, the first rotates it and the rest present a
//  consumed token — indistinguishable from a replay — and the whole chain is
//  revoked. That is the "logged out every fifteen minutes" bug.
//
//  This actor is the only thing in the app that holds credentials, and it
//  guarantees:
//
//    1. At most one `POST /auth/refresh` in flight. Everybody else awaits that
//       same operation.
//    2. A 401 from a request that was sent with an *already superseded* token
//       performs no refresh at all. It just takes the current token and
//       retries. (This is the subtle half: the N concurrent 401s do not arrive
//       simultaneously. Without a generation counter, the ones that land after
//       the first refresh finished would each start another refresh, rotating
//       the chain again and again. That is what the server logs showed —
//       refreshes seconds apart, the later ones 401.)
//    3. The rotated token pair is written to the Keychain *inside* the shared
//       refresh operation, before its value is produced. No waiter can be
//       resumed before the write, so a crash mid-flight cannot lose the chain.
//    4. Waiters are handed the new token directly, so they cannot retry with
//       the stale one they captured before suspending.
//    5. A genuinely rejected refresh clears the session and signals expiry
//       exactly once, however many requests were waiting on it.
//

import Foundation
import OSLog

private let log = Logger(subsystem: "dev.notdone.mytunes", category: "token")

/// Where `StoredCredentials` are persisted. `KeychainStore` in the app; an
/// in-memory double in tests.
protocol CredentialPersisting: Sendable {
    func load(for serverURL: URL) -> StoredCredentials?
    /// `false` when the write did not land — realistically, a write guarded by
    /// an access control attempted while the device is locked. The caller keeps
    /// the pair in memory and tries again later.
    @discardableResult
    func save(_ credentials: StoredCredentials, for serverURL: URL) -> Bool
    func delete(for serverURL: URL)
}

extension KeychainStore: CredentialPersisting {}

/// Owns the token pair, its persistence, and the refresh that rotates it.
actor TokenStore {

    /// An access token together with the generation it belongs to. A caller
    /// hands the generation back when its request 401s, which is how the store
    /// tells "my token is stale" from "somebody already fixed this".
    struct Grant: Sendable, Equatable {
        let accessToken: String
        let generation: UInt64
    }

    /// Exchanges a refresh token for a new session. Injected so this actor
    /// knows nothing about HTTP, and so tests can count the exchanges.
    typealias Exchange = @Sendable (String) async throws -> AuthSession

    // MARK: Stored state

    private let serverURL: URL
    private let persistence: any CredentialPersisting
    private let exchange: Exchange

    private var credentials: StoredCredentials?
    /// Bumped on every successful adoption of a new token pair.
    private var generation: UInt64 = 0
    /// The one refresh allowed to be in flight.
    private var inFlight: Task<Grant, Error>?
    /// Set once the session is terminally gone, so expiry is signalled once.
    private var isExpired = false
    /// A persist that did not land (protected write on a locked device) is
    /// retried the next time the store is used.
    private var needsPersist = false
    private var onSessionExpired: (@Sendable () -> Void)?

    // MARK: Init

    init(
        serverURL: URL,
        persistence: any CredentialPersisting,
        loadEagerly: Bool = true,
        exchange: @escaping Exchange
    ) {
        self.serverURL = serverURL
        self.persistence = persistence
        self.exchange = exchange
        // A Keychain item guarded by an access control cannot be read without
        // an authenticated context, and `load` is deliberately UI-skipping, so
        // this returns nil in that case and the unlock flow supplies the
        // credentials instead.
        if loadEagerly {
            credentials = persistence.load(for: serverURL)
            if credentials != nil { generation = 1 }
        }
    }

    // MARK: Observers

    func setSessionExpiredHandler(_ handler: (@Sendable () -> Void)?) {
        onSessionExpired = handler
    }

    // MARK: Reads

    var user: User? { credentials?.user }
    var hasCredentials: Bool { credentials != nil }
    var refreshToken: String? { credentials?.refreshToken }
    var snapshot: StoredCredentials? { credentials }

    /// The token to put on an outgoing request, refreshing first if the one we
    /// hold has expired.
    func grant() async throws -> Grant {
        guard let credentials else { throw APIError.notAuthenticated }
        if credentials.isAccessTokenFresh {
            if needsPersist { persist(credentials) }
            return Grant(accessToken: credentials.accessToken, generation: generation)
        }
        return try await refresh()
    }

    /// Called when a request made with `stale` came back 401.
    ///
    /// If the token has already moved on, this is the "we were all holding the
    /// same expired token" case: somebody else refreshed while this request was
    /// in flight, so there is nothing to do but retry with what we now have.
    /// Only a 401 against the *current* generation justifies a refresh.
    func grant(invalidating stale: UInt64) async throws -> Grant {
        if generation > stale, let credentials, credentials.isAccessTokenFresh {
            log.debug("401 against generation \(stale) superseded by \(self.generation); no refresh")
            return Grant(accessToken: credentials.accessToken, generation: generation)
        }
        return try await refresh()
    }

    // MARK: The single flight

    /// Joins the refresh in flight, or starts the only one.
    ///
    /// There is no suspension point between reading `inFlight` and assigning
    /// it — `Task.init` does not suspend — so on an actor this check-and-set is
    /// atomic and two callers cannot both become the leader.
    private func refresh() async throws -> Grant {
        if let inFlight {
            log.debug("joining the refresh already in flight")
            return try await inFlight.value
        }
        if isExpired { throw APIError.sessionExpired }
        guard let refreshToken = credentials?.refreshToken else {
            throw APIError.notAuthenticated
        }

        // Unstructured on purpose: the refresh must outlive the cancellation of
        // whichever request happened to trigger it, or cancelling that one
        // request would strand every other waiter.
        let task = Task { try await self.rotate(presenting: refreshToken) }
        inFlight = task
        defer { inFlight = nil }
        return try await task.value
    }

    /// The body of the shared operation. Everything that must happen exactly
    /// once per refresh — the network call, the Keychain write, the expiry
    /// signal — happens in here, before the task's value is produced, so it
    /// happens once no matter how many callers are awaiting it, and no waiter
    /// can observe a half-finished refresh.
    private func rotate(presenting refreshToken: String) async throws -> Grant {
        log.notice("POST /auth/refresh")
        do {
            let session = try await exchange(refreshToken)
            return adopt(StoredCredentials(session: session))
        } catch {
            if (error as? APIError)?.isUnauthorized == true {
                // The server really did revoke the chain. One sign-out, not one
                // per in-flight request.
                invalidate()
                throw APIError.sessionExpired
            }
            // A transport failure leaves the chain intact: keep the credentials
            // so the next attempt can use them.
            throw error
        }
    }

    /// Persists, then publishes. The order matters: this runs inside the shared
    /// task, so the Keychain write has completed before any waiter is resumed.
    @discardableResult
    func adopt(_ fresh: StoredCredentials) -> Grant {
        persist(fresh)
        credentials = fresh
        generation &+= 1
        isExpired = false
        return Grant(accessToken: fresh.accessToken, generation: generation)
    }

    private func persist(_ credentials: StoredCredentials) {
        needsPersist = !persistence.save(credentials, for: serverURL)
        if needsPersist {
            log.error("Could not persist the rotated token pair; will retry")
        }
    }

    /// Drops the session and signals expiry at most once.
    func invalidate() {
        credentials = nil
        persistence.delete(for: serverURL)
        guard !isExpired else { return }
        isExpired = true
        log.notice("refresh token rejected; session is gone")
        onSessionExpired?()
    }

    /// Sign-out: clear without reporting an expiry the user already caused.
    func clear() {
        credentials = nil
        generation &+= 1
        isExpired = false
        inFlight = nil
        persistence.delete(for: serverURL)
    }

    /// Replaces the stored user after `GET /me`, leaving the tokens alone.
    func updateUser(_ user: User) {
        guard var credentials else { return }
        credentials.user = user
        self.credentials = credentials
        persistence.save(credentials, for: serverURL)
    }

    // MARK: Testing hooks

    #if DEBUG
    var currentGeneration: UInt64 { generation }
    #endif
}
