//
//  RefreshSingleFlightTests.swift
//  myTunesTests
//
//  The point of the whole change: N requests that 401 at once must produce
//  exactly one `POST /auth/refresh`.
//
//  The server rotates refresh tokens and treats a replay as theft, revoking the
//  whole chain, so a second refresh presenting the token the first one consumed
//  is what logged the user out every fifteen minutes. These tests fail if the
//  client ever sends that second refresh.
//

import XCTest
@testable import myTunes

// MARK: - A server that 401s until it has been refreshed

/// Lock-protected rather than an actor: `URLProtocol.startLoading()` is
/// synchronous, and the stub has to answer from inside it.
final class StubServer: @unchecked Sendable {

    enum Event: Equatable, CustomStringConvertible {
        /// A request arrived carrying this bearer token.
        case request(path: String, bearer: String?)
        /// `POST /auth/refresh` arrived presenting this refresh token.
        case refresh(presenting: String)
        /// The client persisted this refresh token.
        case persisted(refreshToken: String)

        var description: String {
            switch self {
            case .request(let path, let bearer): "GET \(path) [\(bearer ?? "none")]"
            case .refresh(let token): "POST auth/refresh [\(token)]"
            case .persisted(let token): "persisted \(token)"
            }
        }
    }

    static let shared = StubServer()

    private let lock = NSLock()
    private var _events: [Event] = []
    private var _refreshCount = 0
    private var _acceptedAccessToken = "access-2"
    private var _expectedRefreshToken = "refresh-1"
    private var _generation = 2
    private var _rejectRefresh = false
    private var _refreshDelay: TimeInterval = 0
    private var _neverAccept = false
    /// Spreads the *responses* out: the nth request answered gets n times this.
    /// Lets a burst of requests all leave with the same stale token but have
    /// their 401s arrive minutes apart in miniature — which is the arrival
    /// pattern the real bug needs.
    private var _responseDelayStep: TimeInterval = 0
    private var _served = 0

    func reset(
        acceptedAccessToken: String = "access-2",
        expectedRefreshToken: String = "refresh-1",
        rejectRefresh: Bool = false,
        refreshDelay: TimeInterval = 0,
        responseDelayStep: TimeInterval = 0,
        neverAccept: Bool = false
    ) {
        lock.withLock {
            _events = []
            _refreshCount = 0
            _acceptedAccessToken = acceptedAccessToken
            _expectedRefreshToken = expectedRefreshToken
            _generation = 2
            _rejectRefresh = rejectRefresh
            _refreshDelay = refreshDelay
            _responseDelayStep = responseDelayStep
            _neverAccept = neverAccept
            _served = 0
        }
    }

    /// Every refresh token this server was ever shown, in order. A token
    /// appearing twice is the replay that gets the whole chain revoked.
    var presentedRefreshTokens: [String] {
        lock.withLock {
            _events.compactMap { if case .refresh(let token) = $0 { token } else { nil } }
        }
    }

    var refreshCount: Int { lock.withLock { _refreshCount } }
    var events: [Event] { lock.withLock { _events } }

    func record(_ event: Event) {
        lock.withLock { _events.append(event) }
    }

    /// Count of requests to a given path, refreshes excluded.
    func requestCount(path wanted: String) -> Int {
        lock.withLock {
            _events.filter {
                if case .request(let path, _) = $0 { path == wanted } else { false }
            }.count
        }
    }

    struct Reply {
        var status: Int
        var body: Data
        var delay: TimeInterval = 0
    }

    func respond(to request: URLRequest) -> Reply {
        let path = request.url?.path() ?? ""
        let bearer = request.value(forHTTPHeaderField: "Authorization")
            .flatMap { $0.hasPrefix("Bearer ") ? String($0.dropFirst(7)) : $0 }

        if path.hasSuffix("/auth/refresh") {
            let presented = Self.presentedRefreshToken(in: request) ?? "<none>"
            return lock.withLock {
                _events.append(.refresh(presenting: presented))
                _refreshCount += 1
                let delay = _refreshDelay
                if _rejectRefresh {
                    return Reply(
                        status: 401,
                        body: Self.errorBody(code: "unauthorized", message: "token reuse detected"),
                        delay: delay
                    )
                }
                guard presented == _expectedRefreshToken else {
                    // A replayed (already-rotated) token. This is what the real
                    // server treats as theft: it revokes everything.
                    return Reply(
                        status: 401,
                        body: Self.errorBody(code: "unauthorized", message: "refresh token replayed"),
                        delay: delay
                    )
                }
                _generation += 1
                let access = "access-\(_generation)"
                let refresh = "refresh-\(_generation)"
                _acceptedAccessToken = access
                _expectedRefreshToken = refresh
                return Reply(status: 200, body: Self.sessionBody(access: access, refresh: refresh), delay: delay)
            }
        }

        return lock.withLock {
            _events.append(.request(path: Self.shortPath(path), bearer: bearer))
            let delay = _responseDelayStep * Double(_served)
            _served += 1
            if _neverAccept || bearer != _acceptedAccessToken {
                return Reply(
                    status: 401,
                    body: Self.errorBody(code: "unauthorized", message: "access token expired"),
                    delay: delay
                )
            }
            return Reply(status: 200, body: Self.pageBody(), delay: delay)
        }
    }

    // MARK: Bodies

    private static func shortPath(_ path: String) -> String {
        path.replacingOccurrences(of: "/api/v1/", with: "")
    }

    private static func presentedRefreshToken(in request: URLRequest) -> String? {
        guard let body = request.httpBody ?? request.httpBodyStream.flatMap(readAll),
              let json = try? JSONSerialization.jsonObject(with: body) as? [String: Any]
        else { return nil }
        return json["refresh_token"] as? String
    }

    private static func readAll(_ stream: InputStream) -> Data? {
        stream.open()
        defer { stream.close() }
        var data = Data()
        let size = 4096
        var buffer = [UInt8](repeating: 0, count: size)
        while stream.hasBytesAvailable {
            let read = stream.read(&buffer, maxLength: size)
            if read <= 0 { break }
            data.append(buffer, count: read)
        }
        return data
    }

    private static func sessionBody(access: String, refresh: String) -> Data {
        Data("""
        {
          "access_token": "\(access)",
          "refresh_token": "\(refresh)",
          "expires_in": 900,
          "user": { "id": 1, "username": "austin", "display_name": "Austin", "is_admin": true }
        }
        """.utf8)
    }

    private static func pageBody() -> Data {
        Data(#"{ "items": [], "total": 0 }"#.utf8)
    }

    private static func errorBody(code: String, message: String) -> Data {
        Data(#"{ "error": { "code": "\#(code)", "message": "\#(message)" } }"#.utf8)
    }
}

final class StubURLProtocol: URLProtocol {
    override class func canInit(with request: URLRequest) -> Bool { true }
    override class func canonicalRequest(for request: URLRequest) -> URLRequest { request }

    override func startLoading() {
        let reply = StubServer.shared.respond(to: request)
        let url = request.url!
        // `URLProtocol` is not Sendable; the instance only ever touches its own
        // client, and URLSession keeps it alive until we finish loading.
        nonisolated(unsafe) let me = self
        DispatchQueue.global().asyncAfter(deadline: .now() + reply.delay) {
            guard let client = me.client else { return }
            let response = HTTPURLResponse(
                url: url,
                statusCode: reply.status,
                httpVersion: "HTTP/1.1",
                headerFields: ["Content-Type": "application/json"]
            )!
            client.urlProtocol(me, didReceive: response, cacheStoragePolicy: .notAllowed)
            client.urlProtocol(me, didLoad: reply.body)
            client.urlProtocolDidFinishLoading(me)
        }
    }

    override func stopLoading() {}
}

// MARK: - Credential persistence double

/// In-memory stand-in for the Keychain that records every write into the same
/// event log as the stub server, so ordering can be asserted.
final class RecordingCredentialStore: CredentialPersisting, @unchecked Sendable {
    private let lock = NSLock()
    private var stored: StoredCredentials?
    private(set) var saveCount = 0
    /// A write that takes a measurable moment, as a Keychain write behind an
    /// access control does. Without it the ordering assertion below cannot
    /// tell a write that happens before the waiters are released from one that
    /// merely happens quickly afterwards.
    private let saveDelay: TimeInterval

    init(seeded: StoredCredentials?, saveDelay: TimeInterval = 0) {
        stored = seeded
        self.saveDelay = saveDelay
    }

    func load(for serverURL: URL) -> StoredCredentials? {
        lock.withLock { stored }
    }

    @discardableResult
    func save(_ credentials: StoredCredentials, for serverURL: URL) -> Bool {
        if saveDelay > 0 { Thread.sleep(forTimeInterval: saveDelay) }
        lock.withLock {
            stored = credentials
            saveCount += 1
        }
        StubServer.shared.record(.persisted(refreshToken: credentials.refreshToken))
        return true
    }

    func delete(for serverURL: URL) {
        lock.withLock { stored = nil }
    }

    var current: StoredCredentials? { lock.withLock { stored } }
}

// MARK: - Tests

final class RefreshSingleFlightTests: XCTestCase {

    private let serverURL = URL(string: "https://mytunes.test")!
    private let concurrency = 20

    /// An access token that still *looks* fresh to the client but that the
    /// server rejects — which is exactly the situation on resume, and the only
    /// way to make the client discover the problem as a 401 rather than as a
    /// local expiry check.
    private func seededCredentials(
        access: String = "access-1",
        refresh: String = "refresh-1",
        expiresIn: Int = 3600
    ) -> StoredCredentials {
        StoredCredentials(
            session: AuthSession(
                accessToken: access,
                refreshToken: refresh,
                expiresIn: expiresIn,
                user: User(id: 1, username: "austin", displayName: "Austin", isAdmin: true)
            )
        )
    }

    private func makeClient(
        store: RecordingCredentialStore
    ) -> APIClient {
        let config = URLSessionConfiguration.ephemeral
        config.protocolClasses = [StubURLProtocol.self]
        return APIClient(
            serverURL: serverURL,
            credentialStore: store,
            session: URLSession(configuration: config)
        )
    }

    // MARK: The assertion the whole change exists for

    /// Twenty concurrent requests, all of which 401, while the refresh response
    /// is slow enough that they all pile up on it. Exactly one refresh.
    func testConcurrent401sProduceExactlyOneRefresh() async throws {
        StubServer.shared.reset(refreshDelay: 0.15)
        let store = RecordingCredentialStore(seeded: seededCredentials())
        let client = makeClient(store: store)

        try await withThrowingTaskGroup(of: Page<Artist>.self) { group in
            for _ in 0..<concurrency {
                group.addTask { try await client.artists(limit: 10, offset: 0) }
            }
            var completed = 0
            for try await _ in group { completed += 1 }
            XCTAssertEqual(completed, concurrency, "every request should have succeeded after one refresh")
        }

        XCTAssertEqual(
            StubServer.shared.refreshCount, 1,
            "expected exactly one POST /auth/refresh, got \(StubServer.shared.refreshCount).\n"
                + StubServer.shared.events.map(\.description).joined(separator: "\n")
        )
        XCTAssertEqual(store.current?.refreshToken, "refresh-3", "the rotated pair should be the stored one")
    }

    /// The other half of the problem, and the half the server logs showed:
    /// the N 401s do not arrive together.
    ///
    /// Every request leaves carrying the same stale token, but their 401s come
    /// back spread out — well after the first refresh has finished. A client
    /// that refreshes on every 401 it sees starts a second refresh here, which
    /// rotates the chain again; the third request's 401 then refreshes with a
    /// token the second rotation consumed, the server reads that as a replay,
    /// and the account is revoked. Deduplicating only *simultaneous* refreshes
    /// does not catch this, which is why `TokenStore` tracks a generation.
    func testStaggered401sDoNotRefreshAgain() async throws {
        StubServer.shared.reset(responseDelayStep: 0.05)
        let store = RecordingCredentialStore(seeded: seededCredentials())
        let client = makeClient(store: store)

        try await withThrowingTaskGroup(of: Void.self) { group in
            for _ in 0..<8 {
                group.addTask { _ = try await client.artists(limit: 10, offset: 0) }
            }
            try await group.waitForAll()
        }

        XCTAssertEqual(
            StubServer.shared.refreshCount, 1,
            "a 401 against a superseded token must retry, not refresh again.\n"
                + StubServer.shared.events.map(\.description).joined(separator: "\n")
        )
        let presented = StubServer.shared.presentedRefreshTokens
        XCTAssertEqual(
            presented.count, Set(presented).count,
            "no refresh token may ever be presented twice: \(presented)"
        )
    }

    /// Waiters must retry with the new token, not the stale one they captured
    /// before they suspended.
    func testWaitersRetryWithTheNewToken() async throws {
        StubServer.shared.reset(refreshDelay: 0.15)
        let store = RecordingCredentialStore(seeded: seededCredentials())
        let client = makeClient(store: store)

        try await withThrowingTaskGroup(of: Void.self) { group in
            for _ in 0..<concurrency {
                group.addTask { _ = try await client.artists(limit: 10, offset: 0) }
            }
            try await group.waitForAll()
        }

        let retried = StubServer.shared.events.compactMap { event -> String? in
            if case .request(_, let bearer) = event { return bearer }
            return nil
        }
        XCTAssertEqual(retried.count, concurrency * 2, "each request: one 401, one retry")
        XCTAssertEqual(
            retried.filter { $0 == "access-3" }.count, concurrency,
            "every retry should carry the rotated access token"
        )
    }

    /// The rotated pair must be in the store before any waiter is released, or
    /// a crash mid-flight loses the chain.
    func testRotatedTokenIsPersistedBeforeAnyWaiterRetries() async throws {
        StubServer.shared.reset(refreshDelay: 0.15)
        let store = RecordingCredentialStore(seeded: seededCredentials(), saveDelay: 0.2)
        let client = makeClient(store: store)

        try await withThrowingTaskGroup(of: Void.self) { group in
            for _ in 0..<concurrency {
                group.addTask { _ = try await client.artists(limit: 10, offset: 0) }
            }
            try await group.waitForAll()
        }

        let events = StubServer.shared.events
        let persisted = try XCTUnwrap(
            events.firstIndex(of: .persisted(refreshToken: "refresh-3")),
            "the rotated refresh token was never persisted"
        )
        let firstRetry = try XCTUnwrap(
            events.firstIndex(where: {
                if case .request(_, let bearer) = $0 { return bearer == "access-3" }
                return false
            }),
            "nothing ever retried with the new token"
        )
        XCTAssertLessThan(
            persisted, firstRetry,
            "the Keychain write must complete before a waiter is let go.\n"
                + events.map(\.description).joined(separator: "\n")
        )
    }

    /// A refresh that genuinely fails: one refresh attempt, one sign-out
    /// signal, and every in-flight request reports the session as expired.
    func testRevokedChainSignsOutOnceForAllWaiters() async throws {
        StubServer.shared.reset(rejectRefresh: true, refreshDelay: 0.15)
        let store = RecordingCredentialStore(seeded: seededCredentials())
        let client = makeClient(store: store)

        let expiries = Counter()
        await client.setSessionExpiredHandler { expiries.increment() }

        var failures = 0
        await withTaskGroup(of: Bool.self) { group in
            for _ in 0..<concurrency {
                group.addTask {
                    do {
                        _ = try await client.artists(limit: 10, offset: 0)
                        return false
                    } catch let error as APIError {
                        if case .sessionExpired = error { return true }
                        return false
                    } catch {
                        return false
                    }
                }
            }
            for await reportedExpiry in group where reportedExpiry { failures += 1 }
        }

        XCTAssertEqual(failures, concurrency, "every waiter should see the session as expired")
        XCTAssertEqual(StubServer.shared.refreshCount, 1, "a doomed refresh is still attempted once")
        XCTAssertEqual(expiries.value, 1, "one sign-out, not one per in-flight request")
        XCTAssertNil(store.current, "the dead credentials should have been cleared")
    }

    /// A server that 401s no matter what must not loop: one original request,
    /// one refresh, one retry, then give up.
    func testAPersistent401RetriesOnlyOnce() async {
        StubServer.shared.reset(neverAccept: true)
        let store = RecordingCredentialStore(seeded: seededCredentials())
        let client = makeClient(store: store)

        do {
            _ = try await client.artists(limit: 10, offset: 0)
            XCTFail("a permanently 401ing endpoint should surface an error")
        } catch {
            // expected
        }

        XCTAssertEqual(StubServer.shared.requestCount(path: "library/artists"), 2, "one attempt, one retry")
        XCTAssertEqual(StubServer.shared.refreshCount, 1)
    }

    /// A request whose access token has already expired by the clock refreshes
    /// before it is ever sent — and concurrently, still only once.
    func testLocallyExpiredTokenRefreshesOnceForConcurrentCallers() async throws {
        StubServer.shared.reset(refreshDelay: 0.15)
        // Already expired: the client should not even try the stale token.
        let store = RecordingCredentialStore(seeded: seededCredentials(expiresIn: -60))
        let client = makeClient(store: store)

        try await withThrowingTaskGroup(of: Void.self) { group in
            for _ in 0..<concurrency {
                group.addTask { _ = try await client.artists(limit: 10, offset: 0) }
            }
            try await group.waitForAll()
        }

        XCTAssertEqual(StubServer.shared.refreshCount, 1)
        XCTAssertEqual(
            StubServer.shared.requestCount(path: "library/artists"), concurrency,
            "no request should have been sent with the known-expired token"
        )
    }
}

/// Minimal thread-safe counter for the sign-out signal.
final class Counter: @unchecked Sendable {
    private let lock = NSLock()
    private var count = 0
    func increment() { lock.withLock { count += 1 } }
    var value: Int { lock.withLock { count } }
}
