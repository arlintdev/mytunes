//
//  FamilySignInTests.swift
//  myTunesTests
//
//  The app's half of OIDC sign-in, and its reading of roles.
//
//  PKCE is the piece worth pinning exactly: a challenge computed slightly
//  wrong (padding left on, `+` instead of `-`) works against nothing and fails
//  with a generic "code expired" that says nothing about why. The RFC 7636
//  appendix vector below is the same one every implementation checks against.
//

import Foundation
import Testing
@testable import myTunes

struct FamilySignInTests {

    @Test("PKCE challenge matches the RFC 7636 test vector")
    func rfcVector() {
        // RFC 7636, Appendix B.
        let pkce = OIDCSignIn.PKCE(verifier: "dBjftJeZ4CVP-mB92K27uhbUJU1p1r_wW1gFWFOEjXk")
        #expect(pkce.challenge == "E9Melhoa2OwvFrEMTJguCHaoeK1t8URWbuGJSstw-cM")
    }

    @Test("A fresh verifier is 43 base64url characters, and unique")
    func freshVerifier() {
        let a = OIDCSignIn.PKCE()
        let b = OIDCSignIn.PKCE()
        #expect(a.verifier.count == 43)
        #expect(a.challenge.count == 43)
        #expect(a.verifier != b.verifier)
        let allowed = CharacterSet(charactersIn: "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789-_")
        #expect(a.verifier.unicodeScalars.allSatisfy(allowed.contains))
        #expect(!a.challenge.contains("="))
    }

    @Test("The start URL points at the server, not the provider")
    func startURL() throws {
        let pkce = OIDCSignIn.PKCE(verifier: "dBjftJeZ4CVP-mB92K27uhbUJU1p1r_wW1gFWFOEjXk")
        let url = OIDCSignIn.startURL(
            server: URL(string: "https://music.example.com")!, provider: "google", pkce: pkce)
        let parts = try #require(URLComponents(url: url, resolvingAgainstBaseURL: false))
        #expect(parts.host == "music.example.com")
        #expect(parts.path == "/api/v1/auth/oidc/google/start")
        let q = Dictionary(uniqueKeysWithValues: (parts.queryItems ?? []).map { ($0.name, $0.value ?? "") })
        #expect(q["code_challenge"] == pkce.challenge)
        #expect(q["code_challenge_method"] == "S256")
        #expect(q["redirect_uri"] == "mytunes://auth/callback")
        // The verifier must never be in the URL — that is the whole point.
        #expect(!url.absoluteString.contains(pkce.verifier))
    }

    @Test("Callback outcomes")
    func outcomes() {
        #expect(OIDCSignIn.outcome(of: URL(string: "mytunes://auth/callback?code=abc")!) == .code("abc"))
        #expect(OIDCSignIn.outcome(of: URL(string: "mytunes://auth/callback?error=cancelled")!) == .cancelled)
        let noAccount = OIDCSignIn.outcome(of: URL(string:
            "mytunes://auth/callback?error=no_account&error_description=Ask%20the%20admin")!)
        #expect(noAccount == .failed(code: "no_account", message: "Ask the admin"))
        if case .failed(_, let message) = OIDCSignIn.outcome(of: URL(string: "mytunes://auth/callback?error=x")!) {
            #expect(!message.isEmpty, "a failure with no description still says something")
        } else {
            Issue.record("expected a failure")
        }
        if case .failed(let code, _) = OIDCSignIn.outcome(of: URL(string: "mytunes://auth/callback")!) {
            #expect(code == "malformed")
        } else {
            Issue.record("expected malformed")
        }
    }

    @Test("A user from an older server is an adult, or an admin")
    func roleFallback() throws {
        let admin = try JSONDecoder().decode(User.self, from: Data(
            #"{"id":1,"username":"a","display_name":"A","is_admin":true}"#.utf8))
        #expect(admin.role == .admin)
        let member = try JSONDecoder().decode(User.self, from: Data(
            #"{"id":2,"username":"b","display_name":"B","is_admin":false}"#.utf8))
        #expect(member.role == .member)
        let child = try JSONDecoder().decode(User.self, from: Data(
            #"{"id":3,"username":"c","display_name":"C","is_admin":false,"role":"child"}"#.utf8))
        #expect(child.role == .child)
    }

    @Test("Songs and albums are shared only with children; playlists with anyone else")
    func shareEligibility() {
        let kid = Account(id: 3, username: "k", displayName: "K", role: .child)
        let adult = Account(id: 2, username: "s", displayName: "S", role: .member)
        let me = Account(id: 1, username: "a", displayName: "A", role: .admin)

        let album = ShareTarget(kind: .album, id: 9, title: "Kid A")
        #expect(album.eligible(kid, me: 1))
        #expect(!album.eligible(adult, me: 1), "an adult already sees every album")
        #expect(!album.eligible(me, me: 1))

        let playlist = ShareTarget(kind: .playlist, id: 4, title: "Car Songs")
        #expect(playlist.eligible(kid, me: 1))
        #expect(playlist.eligible(adult, me: 1))
        #expect(!playlist.eligible(me, me: 1), "not with yourself")
    }

    @Test("A playlist reports whether it was shared with this account")
    func sharedPlaylist() throws {
        let shared = try JSONDecoder().decode(Playlist.self, from: Data(
            #"{"id":1,"name":"Car Songs","shared":true}"#.utf8))
        #expect(shared.shared)
        let old = try JSONDecoder().decode(Playlist.self, from: Data(#"{"id":1,"name":"Mine"}"#.utf8))
        #expect(!old.shared)
    }

    @Test("Auth methods from an older server mean password only")
    func authMethodsDefault() throws {
        let m = try JSONDecoder().decode(AuthMethods.self, from: Data("{}".utf8))
        #expect(m.password)
        #expect(m.oidc.isEmpty)
    }
}
