//
//  ServerSettings.swift
//  myTunes
//
//  There is no hardcoded host. The user types a server URL; we normalise it,
//  persist it, and hang the API base path off it.
//

import Foundation

enum ServerSettings {
    private static let key = "dev.notdone.mytunes.serverURL"

    static var serverURL: URL? {
        get {
            guard let raw = UserDefaults.standard.string(forKey: key) else { return nil }
            return URL(string: raw)
        }
        set {
            if let newValue {
                UserDefaults.standard.set(newValue.absoluteString, forKey: key)
            } else {
                UserDefaults.standard.removeObject(forKey: key)
            }
        }
    }

    /// Accepts `example.com`, `example.com:8080`, `http://box.local`,
    /// `https://music.example.com/`, and trims a trailing `/api/v1` the user
    /// may have pasted from the docs.
    static func normalise(_ input: String) -> URL? {
        var text = input.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !text.isEmpty else { return nil }

        if !text.contains("://") {
            // Bare hostnames default to https, except obvious local development
            // hosts which usually are not running TLS.
            let host = text.split(separator: "/").first.map(String.init) ?? text
            let bareHost = host.split(separator: ":").first.map(String.init) ?? host
            let isLocal = bareHost == "localhost"
                || bareHost.hasSuffix(".local")
                || bareHost.hasPrefix("127.")
                || bareHost.hasPrefix("192.168.")
                || bareHost.hasPrefix("10.")
            text = (isLocal ? "http://" : "https://") + text
        }

        while text.hasSuffix("/") { text.removeLast() }
        for suffix in ["/api/v1", "/api"] where text.hasSuffix(suffix) {
            text.removeLast(suffix.count)
        }

        guard var components = URLComponents(string: text),
              let host = components.host, !host.isEmpty
        else { return nil }
        components.path = components.path == "/" ? "" : components.path
        components.query = nil
        components.fragment = nil
        return components.url
    }
}

extension URL {
    /// `https://host` → `https://host/api/v1`
    var apiBase: URL {
        appending(path: "api/v1")
    }
}
