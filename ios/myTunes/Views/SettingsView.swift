//
//  SettingsView.swift
//  myTunes
//

import SwiftUI

struct SettingsView: View {
    @Environment(AppModel.self) private var app
    @Environment(\.dismiss) private var dismiss
    @State private var confirmingSignOut = false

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
                        ForEach(health.providers) { provider in
                            HStack {
                                Text(provider.name.capitalized)
                                Spacer()
                                Label(
                                    provider.healthy ? "Healthy" : "Unavailable",
                                    systemImage: provider.healthy ? "checkmark.circle.fill" : "xmark.circle.fill"
                                )
                                .font(.caption.weight(.semibold))
                                .foregroundStyle(provider.healthy ? .green : .red)
                            }
                            .accessibilityElement(children: .combine)
                        }
                    }
                }

                Section {
                    Button("Refresh Server Info", systemImage: "arrow.clockwise") {
                        Task { await app.refreshHealth() }
                    }
                    Button("Sign Out", systemImage: "rectangle.portrait.and.arrow.right", role: .destructive) {
                        confirmingSignOut = true
                    }
                }

                Section {
                    LabeledContent("myTunes", value: appVersion)
                } footer: {
                    Text("Tokens are stored in the iOS Keychain. Signing out revokes the refresh token on the server and clears them from this device.")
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
            .task { await app.refreshHealth() }
        }
    }

    private var appVersion: String {
        let version = Bundle.main.infoDictionary?["CFBundleShortVersionString"] as? String ?? "1.0"
        let build = Bundle.main.infoDictionary?["CFBundleVersion"] as? String ?? "1"
        return "\(version) (\(build))"
    }
}
