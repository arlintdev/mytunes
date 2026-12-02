//
//  LoginView.swift
//  myTunes
//
//  The server address is user-entered and persisted; there is no hardcoded
//  host. Tokens go to the Keychain, never UserDefaults.
//

import SwiftUI

struct LoginView: View {
    @Environment(AppModel.self) private var app

    @State private var server: String = ServerSettings.serverURL?.absoluteString ?? ""
    @State private var username: String = ""
    @State private var password: String = ""
    @State private var isSubmitting = false
    @State private var errorMessage: String?

    @FocusState private var focus: Field?

    private enum Field: Hashable { case server, username, password }

    private var canSubmit: Bool {
        !server.trimmingCharacters(in: .whitespaces).isEmpty
            && !username.trimmingCharacters(in: .whitespaces).isEmpty
            && !password.isEmpty
            && !isSubmitting
    }

    var body: some View {
        ScrollView {
            VStack(spacing: 28) {
                header

                VStack(spacing: 14) {
                    field(
                        title: "Server",
                        prompt: "music.example.com",
                        text: $server,
                        field: .server,
                        icon: "server.rack"
                    )
                    .textInputAutocapitalization(.never)
                    .keyboardType(.URL)
                    .autocorrectionDisabled()
                    .textContentType(.URL)
                    .submitLabel(.next)

                    field(
                        title: "Username",
                        prompt: "austin",
                        text: $username,
                        field: .username,
                        icon: "person"
                    )
                    .textInputAutocapitalization(.never)
                    .autocorrectionDisabled()
                    .textContentType(.username)
                    .submitLabel(.next)

                    secureField

                    Text("myTunes stores your sign-in in the iOS Keychain and remembers this server address.")
                        .font(.caption)
                        .foregroundStyle(Theme.tertiaryText)
                        .frame(maxWidth: .infinity, alignment: .leading)
                        .padding(.top, 2)
                }

                if let errorMessage {
                    Label(errorMessage, systemImage: "exclamationmark.triangle.fill")
                        .font(.footnote)
                        .foregroundStyle(Theme.accent)
                        .frame(maxWidth: .infinity, alignment: .leading)
                        .fixedSize(horizontal: false, vertical: true)
                        .accessibilityAddTraits(.isStaticText)
                }

                Button {
                    Task { await signIn() }
                } label: {
                    HStack(spacing: 8) {
                        if isSubmitting {
                            ProgressView().controlSize(.small).tint(.white)
                        }
                        Text(isSubmitting ? "Signing in…" : "Sign In")
                            .fontWeight(.semibold)
                    }
                    .frame(maxWidth: .infinity)
                    .frame(minHeight: 30)
                }
                .buttonStyle(.borderedProminent)
                .controlSize(.large)
                .disabled(!canSubmit)
                .accessibilityLabel("Sign in to the myTunes server")

                VStack(spacing: 10) {
                    Text("No server yet?")
                        .font(.footnote)
                        .foregroundStyle(Theme.tertiaryText)
                    Button("Explore demo mode") {
                        Task { await app.enterDemoMode() }
                    }
                    .font(.subheadline.weight(.medium))
                    .accessibilityHint("Browses a sample library with no server connection")
                }
                .padding(.top, 4)
            }
            .padding(.horizontal, 24)
            .padding(.vertical, 40)
            .frame(maxWidth: 520)
            .frame(maxWidth: .infinity)
        }
        .scrollDismissesKeyboard(.interactively)
        .myTunesBackground()
        .onSubmit(advanceFocus)
    }

    // MARK: Pieces

    private var header: some View {
        VStack(spacing: 14) {
            // The app icon's mark, drawn rather than imported: a record on the
            // accent gradient. The sign-in screen is the first thing anyone
            // sees, and it should be the same object that is on their home
            // screen.
            ZStack {
                RoundedRectangle(cornerRadius: 22, style: .continuous)
                    .fill(Theme.accentGradient)
                    .frame(width: 84, height: 84)
                Circle()
                    .fill(Color.black.opacity(0.82))
                    .frame(width: 62, height: 62)
                ForEach([56.0, 44.0, 32.0], id: \.self) { diameter in
                    Circle()
                        .strokeBorder(.white.opacity(0.85), lineWidth: 2.4)
                        .frame(width: diameter, height: diameter)
                }
                Circle()
                    .fill(Theme.accentGradient)
                    .frame(width: 21, height: 21)
                Circle()
                    .fill(Color.black.opacity(0.82))
                    .frame(width: 4, height: 4)
            }
            .shadow(color: Theme.accent.opacity(0.35), radius: 20, y: 10)
            .accessibilityHidden(true)

            Text("myTunes")
                .font(.largeTitle.bold())
                .foregroundStyle(Theme.primaryText)
            Text("Your library, your server.")
                .font(.subheadline)
                .foregroundStyle(Theme.secondaryText)
        }
        .padding(.bottom, 8)
    }

    private func field(
        title: String,
        prompt: String,
        text: Binding<String>,
        field: Field,
        icon: String
    ) -> some View {
        VStack(alignment: .leading, spacing: 6) {
            Text(title)
                .font(.caption.weight(.semibold))
                .foregroundStyle(Theme.secondaryText)
            HStack(spacing: 10) {
                Image(systemName: icon)
                    .foregroundStyle(Theme.tertiaryText)
                    .frame(width: 18)
                    .accessibilityHidden(true)
                TextField(prompt, text: text)
                    .focused($focus, equals: field)
                    .foregroundStyle(Theme.primaryText)
            }
            .padding(12)
            .background(Theme.surface, in: .rect(cornerRadius: 12))
            .overlay(
                RoundedRectangle(cornerRadius: 12)
                    .stroke(focus == field ? Theme.accent.opacity(0.7) : Theme.hairline)
            )
        }
        .accessibilityElement(children: .combine)
    }

    private var secureField: some View {
        VStack(alignment: .leading, spacing: 6) {
            Text("Password")
                .font(.caption.weight(.semibold))
                .foregroundStyle(Theme.secondaryText)
            HStack(spacing: 10) {
                Image(systemName: "lock")
                    .foregroundStyle(Theme.tertiaryText)
                    .frame(width: 18)
                    .accessibilityHidden(true)
                SecureField("••••••••", text: $password)
                    .focused($focus, equals: .password)
                    .textContentType(.password)
                    .foregroundStyle(Theme.primaryText)
                    .submitLabel(.go)
            }
            .padding(12)
            .background(Theme.surface, in: .rect(cornerRadius: 12))
            .overlay(
                RoundedRectangle(cornerRadius: 12)
                    .stroke(focus == .password ? Theme.accent.opacity(0.7) : Theme.hairline)
            )
        }
        .accessibilityElement(children: .combine)
    }

    // MARK: Actions

    private func advanceFocus() {
        switch focus {
        case .server: focus = .username
        case .username: focus = .password
        case .password, nil:
            focus = nil
            if canSubmit { Task { await signIn() } }
        }
    }

    private func signIn() async {
        guard canSubmit else { return }
        isSubmitting = true
        errorMessage = nil
        focus = nil
        do {
            try await app.signIn(
                server: server,
                username: username.trimmingCharacters(in: .whitespaces),
                password: password
            )
            password = ""
        } catch {
            errorMessage = (error as? LocalizedError)?.errorDescription ?? error.localizedDescription
        }
        isSubmitting = false
    }
}

#Preview {
    LoginView()
        .environment(AppModel())
        .preferredColorScheme(.dark)
}
