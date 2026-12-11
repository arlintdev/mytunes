//
//  SettingsView.swift
//  myTunes
//

import SwiftUI

struct SettingsView: View {
    @Environment(AppModel.self) private var app
    @Environment(\.dismiss) private var dismiss
    @State private var confirmingSignOut = false
    @State private var confirmingDeleteAccount = false
    @State private var deletingAccount = false
    @State private var deleteAccountError: String?

    var body: some View {
        NavigationStack {
            List {
                Section("Account") {
                    if let user = app.currentUser {
                        LabeledContent("Signed in as", value: user.displayName)
                        LabeledContent("Username", value: user.username)
                        if user.isAdmin {
                            Label("Administrator", systemImage: "key.fill")
                                .foregroundStyle(Theme.accentSecondary)
                        }
                    }
                    LabeledContent("Server", value: app.isDemoMode ? "Demo mode" : (app.serverURL?.absoluteString ?? "—"))
                }

                if app.isDemoMode {
                    Section {
                        Label(
                            "Demo mode serves sample data from inside the app. Nothing leaves the device, and playback uses generated audio.",
                            systemImage: "info.circle"
                        )
                        .font(.footnote)
                        .foregroundStyle(Theme.secondaryText)
                    }
                }

                // Admins only. `familyAdmin` is nil for everyone else, so the
                // section does not exist for them rather than being disabled.
                if app.familyAdmin != nil {
                    Section {
                        NavigationLink {
                            FamilyView()
                        } label: {
                            Label("Family", systemImage: "person.3")
                        }
                    } footer: {
                        Text("Create accounts, and choose what music each child can see.")
                    }
                }

                // Admins only, like Family: which catalogs artist pages come
                // from (docs/API.md §20.8).
                if let catalogAdmin = app.catalogAdmin {
                    Section {
                        NavigationLink {
                            CatalogSettingsView(api: catalogAdmin)
                        } label: {
                            Label("Find New Music", systemImage: "sparkle.magnifyingglass")
                        }
                    } footer: {
                        Text("Choose the catalogs people can search for any artist's music.")
                    }
                }

                // Every account, children included: an agent can only ever do
                // what the account that connected it can. Not in demo mode,
                // which has no server for an agent to reach.
                if !app.isDemoMode, app.agentsAPI != nil {
                    Section {
                        NavigationLink {
                            ConnectedAgentsView()
                        } label: {
                            Label("Connected Agents", systemImage: "sparkles")
                        }
                    } footer: {
                        Text("Let an AI agent like Claude search, add to Wanted and organise your playlists and favourites.")
                    }
                }

                playbackSection
                videoSection

                offlineSection

                if !app.isDemoMode {
                    biometricSection
                }

                if let health = app.health {
                    Section("Server") {
                        LabeledContent("Status", value: health.status)
                        LabeledContent("Version", value: health.version)
                        LabeledContent("Artists", value: "\(health.library.artists)")
                        LabeledContent("Albums", value: "\(health.library.albums)")
                        LabeledContent("Tracks", value: "\(health.library.tracks)")
                        if let lastScan = health.library.lastScan {
                            LabeledContent(
                                "Last scan",
                                value: lastScan.formatted(date: .abbreviated, time: .shortened)
                            )
                        }
                        // Sources come from `GET /providers`, and are rendered
                        // with the display name the server supplied — the only
                        // provider string this app may put on screen. A server
                        // with no providers simply lists none, which is a
                        // supported configuration and not a fault.
                        ForEach(app.providers) { source in
                            HStack {
                                Text(source.displayName)
                                Spacer()
                                Label(
                                    source.healthy ? "Healthy" : "Unavailable",
                                    systemImage: source.healthy ? "checkmark.circle.fill" : "xmark.circle.fill"
                                )
                                .font(.caption.weight(.semibold))
                                .foregroundStyle(source.healthy ? .green : .red)
                            }
                            .accessibilityElement(children: .combine)
                        }
                    }
                }

                Section {
                    Button("Refresh Server Info", systemImage: "arrow.clockwise") {
                        // Re-reads the provider list too, so turning a
                        // provider on at the server shows up here without
                        // relaunching.
                        Task { await app.refreshServerState() }
                    }
                    Button("Sign Out", systemImage: "rectangle.portrait.and.arrow.right", role: .destructive) {
                        confirmingSignOut = true
                    }
                }

                // Not for a child — their account is the admin's to manage,
                // and the server refuses it anyway — and not in demo mode,
                // which has no account to delete.
                if !app.isDemoMode, app.role != .child {
                    Section {
                        Button(role: .destructive) {
                            confirmingDeleteAccount = true
                        } label: {
                            HStack {
                                Label("Delete Account…", systemImage: "person.crop.circle.badge.xmark")
                                if deletingAccount {
                                    Spacer()
                                    ProgressView().controlSize(.small)
                                }
                            }
                        }
                        .disabled(deletingAccount)
                    } footer: {
                        Text("Deletes your account on this server, with your playlists, favourites and Wanted list. The music in the library stays.")
                    }
                }

                Section {
                    LabeledContent("myTunes", value: appVersion)
                    Link(destination: URL(string: "https://github.com/arlintdev/mytunes")!) {
                        Label("Source Code", systemImage: "chevron.left.forwardslash.chevron.right")
                    }
                    Link(destination: URL(string: "https://github.com/arlintdev/mytunes/blob/main/PRIVACY.md")!) {
                        Label("Privacy Policy", systemImage: "hand.raised")
                    }
                } header: {
                    Text("About")
                } footer: {
                    Text("myTunes is free software under the GNU GPL v3. It collects nothing; it talks only to the server you sign in to.")
                }
            }
            .navigationTitle("Settings")
            .toolbar {
                ToolbarItem(placement: .confirmationAction) {
                    Button("Done") { dismiss() }
                }
            }
            .confirmationDialog(
                "Sign out of myTunes?",
                isPresented: $confirmingSignOut,
                titleVisibility: .visible
            ) {
                Button("Sign Out", role: .destructive) {
                    Task {
                        await app.signOut()
                        dismiss()
                    }
                }
                Button("Cancel", role: .cancel) {}
            }
            // A centred alert, not a sheet from the bottom: this cannot be
            // undone, and it should not be one stray tap away.
            .alert("Delete your account?", isPresented: $confirmingDeleteAccount) {
                Button("Delete Account", role: .destructive) {
                    Task { await deleteAccount() }
                }
                Button("Cancel", role: .cancel) {}
            } message: {
                Text("Your playlists, favourites and Wanted list on this server are deleted for good, and you are signed out on every device.")
            }
            .alert(
                "Could not delete your account",
                isPresented: Binding(
                    get: { deleteAccountError != nil },
                    set: { if !$0 { deleteAccountError = nil } }
                )
            ) {
                Button("OK", role: .cancel) {}
            } message: {
                Text(deleteAccountError ?? "")
            }
            .task {
                app.refreshBiometricAvailability()
                await app.refreshHealth()
            }
        }
    }

    // MARK: Offline favourites

    /// One switch. After it, favouriting a track is what says "keep this with
    /// me", and the space it uses is on screen rather than a mystery.
    @ViewBuilder
    // MARK: Playback

    private var playbackSection: some View {
        Section {
            Toggle(isOn: Binding(
                get: { app.player.volumeEqualization },
                set: { app.player.volumeEqualization = $0 }
            )) {
                Label("Volume Equalisation", systemImage: "speaker.wave.2.circle")
            }

            if app.player.volumeEqualization, let description = app.player.loudnessDescription {
                LabeledContent("This Track", value: description)
                    .font(.footnote)
            }
        } header: {
            Text("Playback")
        } footer: {
            // Says what it actually does, including the half it cannot do. A
            // user who turns this on expecting quiet tracks to come up and
            // finds they have not should be able to read why here rather than
            // conclude the feature is broken.
            Text(
                "Evens out the jumps between tracks by turning loud ones down; quiet ones "
                + "are never turned up. Tracks the server has not measured yet play at "
                + "their own level."
            )
        }
    }

    // MARK: Music videos

    /// The one setting music videos need, with the big services' default:
    /// videos on Wi-Fi, the song alone on cellular.
    private var videoSection: some View {
        Section {
            Picker(selection: Binding(
                get: { app.videoPolicy.setting },
                set: { app.videoPolicy.setting = $0 }
            )) {
                ForEach(VideoPolicy.Setting.allCases) { Text($0.label).tag($0) }
            } label: {
                Label("Music Videos", systemImage: "play.rectangle")
            }
        } footer: {
            Text(
                "Songs with a music video play it in Now Playing. A video uses many times "
                + "the data of its song, so on Wi-Fi Only, a phone's hotspot and Low Data "
                + "Mode count as cellular. Offline favourites are audio only."
            )
        }
    }

    private var offlineSection: some View {
        Section {
            Toggle(isOn: Binding(
                get: { app.offline.isEnabled },
                set: { on in Task { await app.offline.setEnabled(on) } }
            )) {
                Label("Keep Favourites Offline", systemImage: "arrow.down.circle")
            }

            if app.offline.isEnabled {
                LabeledContent("Kept") {
                    Text("\(app.offline.storedCount) \(app.offline.storedCount == 1 ? "track" : "tracks")")
                }
                LabeledContent("Space Used", value: app.offline.usedDescription)
                if app.offline.isWorking {
                    HStack {
                        Label("Downloading", systemImage: "arrow.down")
                        Spacer()
                        Text("\(app.offline.activeCount) left")
                            .foregroundStyle(Theme.secondaryText)
                        ProgressView().controlSize(.small)
                    }
                    .accessibilityElement(children: .combine)
                }
                if let error = app.offline.lastError {
                    Label(error, systemImage: "exclamationmark.triangle")
                        .font(.footnote)
                        .foregroundStyle(.orange)
                }
            }
        } header: {
            Text("Offline")
        } footer: {
            Text(
                app.offline.isEnabled
                    ? "Every track you favourite is downloaded to this \(Platform.deviceName) and played from "
                        + "here instead of the network. Unfavouriting a track gives the space back, "
                        + "and turning this off deletes all of it."
                    : "Favourite a track and myTunes will keep a copy on this \(Platform.deviceName), so it plays "
                        + "with no network at all. Off by default; nothing is downloaded until you "
                        + "turn it on."
            )
        }
    }

    // MARK: Biometric unlock

    @ViewBuilder
    private var biometricSection: some View {
        Section {
            switch app.biometrics {
            case .unavailable:
                Label(
                    "This \(Platform.deviceName) has no biometrics and no "
                        + "\(BiometricLock.Availability.fallbackName) set up, so myTunes "
                        + "will ask for your password when it needs to sign in again.",
                    systemImage: "lock.slash"
                )
                .font(.footnote)
                .foregroundStyle(Theme.secondaryText)
            case .passcodeOnly, .faceID, .touchID, .opticID:
                toggle(
                    title: app.biometrics.toggleTitle,
                    symbol: app.biometrics.symbol
                )
            }

            if app.isBiometricUnlockEnabled {
                Button("Lock Now", systemImage: "lock.fill") {
                    app.lockNow()
                    dismiss()
                }
            }
        } header: {
            Text("Security")
        } footer: {
            Text(biometricFooter)
        }
    }

    private func toggle(title: String, symbol: String) -> some View {
        Toggle(isOn: Binding(
            get: { app.isBiometricUnlockEnabled },
            set: { on in Task { await app.setBiometricUnlock(on) } }
        )) {
            Label(title, systemImage: symbol)
        }
    }

    /// What this actually protects, which is not the same sentence on every
    /// platform — see `BiometricLock.isKeychainTheGate`.
    private var biometricFooter: String {
        guard app.biometrics != .unavailable else {
            return "Nothing extra is stored on this \(Platform.deviceName) either way."
        }
        let ways = app.biometrics.isBiometric
            ? "\(app.biometrics.label) — or this \(Platform.deviceName)'s "
                + "\(BiometricLock.Availability.fallbackName) if \(app.biometrics.label) "
                + "is unavailable"
            : "this \(Platform.deviceName)'s \(BiometricLock.Availability.fallbackName)"

        if BiometricLock.isKeychainTheGate {
            return "Your tokens stay in the Keychain behind an access control, so the "
                + "Keychain itself will not release them without \(ways). Your password "
                + "is never stored, and typing it stays the last resort."
        }
        return "myTunes asks for \(ways) before it opens. Your tokens stay in "
            + "the login keychain, which your account password already protects: putting "
            + "them behind \(app.biometrics.label) itself needs a signed keychain "
            + "entitlement that a locally built \(Platform.deviceName) app does not have, "
            + "so this is a lock on the app rather than on the Keychain. Your password is "
            + "never stored."
    }

    private func deleteAccount() async {
        deletingAccount = true
        defer { deletingAccount = false }
        do {
            try await app.deleteAccount()
            dismiss()
        } catch {
            deleteAccountError = error.localizedDescription
        }
    }

    private var appVersion: String {
        let version = Bundle.main.infoDictionary?["CFBundleShortVersionString"] as? String ?? "1.0"
        let build = Bundle.main.infoDictionary?["CFBundleVersion"] as? String ?? "1"
        return "\(version) (\(build))"
    }
}
