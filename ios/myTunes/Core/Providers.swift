//
//  Providers.swift
//  myTunes
//
//  What the app knows about providers, which is only what the server told it.
//
//  There are no provider names in this file, or anywhere else in the app. The
//  app cannot name a provider, cannot draw an icon for one, and has no branch
//  keyed on which one is configured. Everything it does with a provider comes
//  from `GET /api/v1/providers`: a stable `name` it passes back without ever
//  reading, a `display_name` it renders, a `healthy` flag, and a set of
//  capabilities that decide which UI is worth drawing at all. A provider that
//  exists on one person's server and nowhere else works here unmodified.
//
//  See docs/PLUGINS.md.
//

import Foundation

// MARK: - Capabilities

/// What a provider can do, as the server reports it.
///
/// Decoding is deliberately total: every capability defaults to `false`, an
/// absent `capabilities` object means "none of them", a value of the wrong
/// type counts as absent, and unknown extra capabilities are ignored. A server
/// newer than this app must be able to add a capability without breaking it,
/// and an older one must be able to omit one.
struct ProviderCapabilities: Codable, Sendable, Hashable {
    /// The provider has a catalogue to search.
    var search: Bool
    /// The kinds it can find and fetch, as opaque contract strings. Unknown
    /// values are kept rather than dropped: they are the server's vocabulary,
    /// and this app only maps the ones it has UI for.
    var kinds: [String]
    /// It accepts requests, so a result may be offered with a Request button.
    var request: Bool
    /// An in-flight request can be abandoned at the provider.
    var cancel: Bool
    /// It reports progress while working.
    var progress: Bool

    init(
        search: Bool = false,
        kinds: [String] = [],
        request: Bool = false,
        cancel: Bool = false,
        progress: Bool = false
    ) {
        self.search = search
        self.kinds = kinds
        self.request = request
        self.cancel = cancel
        self.progress = progress
    }

    enum CodingKeys: String, CodingKey {
        case search, kinds, request, cancel, progress
    }

    init(from decoder: any Decoder) throws {
        guard let c = try? decoder.container(keyedBy: CodingKeys.self) else {
            // `capabilities: null`, or something that is not an object at all.
            self.init()
            return
        }
        // `try?` rather than `try`: a capability of the wrong type is as good
        // as missing, and must not cost us the whole provider list.
        self.init(
            search: (try? c.decodeIfPresent(Bool.self, forKey: .search)) ?? false,
            kinds: (try? c.decodeIfPresent([String].self, forKey: .kinds)) ?? [],
            request: (try? c.decodeIfPresent(Bool.self, forKey: .request)) ?? false,
            cancel: (try? c.decodeIfPresent(Bool.self, forKey: .cancel)) ?? false,
            progress: (try? c.decodeIfPresent(Bool.self, forKey: .progress)) ?? false
        )
    }
}

// MARK: - A provider

/// One entry from `GET /api/v1/providers`.
struct ProviderInfo: Codable, Sendable, Hashable, Identifiable {
    /// Stable id. Passed back to the server verbatim, never parsed, never shown.
    var name: String
    /// The only provider string this app ever renders.
    var displayName: String
    /// Reachable right now. False means *this source* is unavailable and
    /// nothing more — the library is unaffected either way.
    var healthy: Bool
    var capabilities: ProviderCapabilities

    var id: String { name }

    init(
        name: String,
        displayName: String,
        healthy: Bool = true,
        capabilities: ProviderCapabilities = ProviderCapabilities()
    ) {
        self.name = name
        self.displayName = displayName
        self.healthy = healthy
        self.capabilities = capabilities
    }

    enum CodingKeys: String, CodingKey {
        case name, healthy, capabilities
        case displayName = "display_name"
    }

    init(from decoder: any Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        // A provider with no name cannot be used for anything — searches are
        // addressed by it — so this is the one field worth failing on. The
        // envelope drops an entry that fails rather than the whole list.
        let name = try c.decode(String.self, forKey: .name)
        let display = ((try? c.decodeIfPresent(String.self, forKey: .displayName)) ?? nil)?
            .trimmingCharacters(in: .whitespacesAndNewlines) ?? ""
        self.init(
            name: name,
            // The contract guarantees a non-empty display_name. If one ever
            // arrives empty, the server's own id is still the server's word
            // for it, and is better than inventing a label here.
            displayName: display.isEmpty ? name : display,
            healthy: (try? c.decodeIfPresent(Bool.self, forKey: .healthy)) ?? false,
            capabilities: (try? c.decodeIfPresent(ProviderCapabilities.self, forKey: .capabilities))
                ?? ProviderCapabilities()
        )
    }

    /// Scopes the search UI may offer for this source, from the kinds it
    /// reported. Kinds this app has no UI for are ignored, which is what lets
    /// a server introduce one without an app update.
    var searchScopes: [SearchScope] {
        // A source that deals in one kind of thing needs no filter: "all" and
        // that kind are the same list. The count is of what the *server* said,
        // not of what this app understands, so a source with an album and
        // something this app has never heard of still offers "All | Albums" —
        // the distinction is real even though the other kind has no UI.
        guard capabilities.kinds.count > 1 else { return [] }
        let known = capabilities.kinds
            .compactMap(SearchScope.init(rawValue:))
            .filter { $0 != .all }
        guard !known.isEmpty else { return [] }
        return [.all] + known
    }
}

// MARK: - The envelope

/// `{ "providers": [...] }`, decoded leniently.
///
/// A missing or null list, or an entry the app cannot make sense of, must leave
/// the app working rather than throwing: "no providers" is a supported
/// configuration, not an error.
struct ProvidersEnvelope: Decodable, Sendable {
    var providers: [ProviderInfo]
    /// Whether this account may ask for music videos (docs/API.md §18).
    /// Absent from an older server, which has none.
    var videos: Bool

    enum CodingKeys: String, CodingKey { case providers, videos }

    init(from decoder: any Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        providers = ((try? c.decodeIfPresent(LossyArray<ProviderInfo>.self, forKey: .providers))
            ?? nil)?.elements ?? []
        videos = (try? c.decodeIfPresent(Bool.self, forKey: .videos)) ?? false
    }

    init(providers: [ProviderInfo], videos: Bool = false) {
        self.providers = providers
        self.videos = videos
    }
}

/// An array that skips elements it cannot decode instead of failing.
struct LossyArray<Element: Decodable & Sendable>: Decodable, Sendable {
    var elements: [Element]

    init(from decoder: any Decoder) throws {
        var container = try decoder.unkeyedContainer()
        var out: [Element] = []
        while !container.isAtEnd {
            if let element = try? container.decode(Element.self) {
                out.append(element)
            } else {
                // Step over whatever it was, so one bad entry does not stall
                // the decode.
                _ = try? container.decode(AnyJSONValue.self)
            }
        }
        elements = out
    }
}

/// Decodes and discards any JSON value, so a skipped element can be stepped
/// over without knowing its shape.
private struct AnyJSONValue: Decodable {
    init(from decoder: any Decoder) throws {
        if let keyed = try? decoder.container(keyedBy: AnyKey.self) {
            for key in keyed.allKeys { _ = try? keyed.decode(AnyJSONValue.self, forKey: key) }
            return
        }
        if var unkeyed = try? decoder.unkeyedContainer() {
            while !unkeyed.isAtEnd { _ = try? unkeyed.decode(AnyJSONValue.self) }
            return
        }
        _ = try? decoder.singleValueContainer().decodeNil()
    }

    private struct AnyKey: CodingKey {
        var stringValue: String
        var intValue: Int? { nil }
        init?(stringValue: String) { self.stringValue = stringValue }
        init?(intValue: Int) { return nil }
    }
}
