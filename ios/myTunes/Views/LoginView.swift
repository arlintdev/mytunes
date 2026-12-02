//
//  LoginView.swift
//  myTunes
//
//  The server address is user-entered and persisted; there is no hardcoded
//  host. Tokens go to the Keychain, never UserDefaults.
//

import AuthenticationServices
import SwiftUI

struct LoginView: View {
    @Environment(AppModel.self) private var app
    @Environment(\.webAuthenticationSession) private var webAuthenticationSession

    @State private var server: String = ServerSettings.serverURL?.absoluteString ?? ""
    @State private var username: String = ""
    @State private var password: String = ""
    @State private var isSubmitting = false
    @State private var errorMessage: String?
    /// How the typed server can be signed in to. Nil until it has answered,
    /// and nil for a server that cannot be reached — both of which mean
    /// "password only", the one method every myTunes server supports.
    @State private var methods: AuthMethods?
    /// The provider whose sign-in is in flight, so its button shows progress
    /// and the others cannot be tapped over it.
    @State private var signingInWith: String?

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
                    .serverAddressEntry()

                    field(
                        title: "Username",
                        prompt: "username",
                        text: $username,
                        field: .username,
                        icon: "person"
                    )
                    .usernameEntry()

                    secureField

                    Text("myTunes stores your sign-in in the \(Platform.keychainName) and remembers this server address.")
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
                .disabled(!canSubmit || signingInWith != nil)
                .accessibilityLabel("Sign in to the myTunes server")

                if let providers = methods?.oidc, !providers.isEmpty {
                    otherSignIns(providers)
                }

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
        // Ask the server how it can be signed in to, once typing pauses. Keyed
        // on the address, so editing it cancels the previous question rather
        // than racing it — a slow answer for "music.exa" must not overwrite
        // the one for "music.example.com".
        .task(id: server) {
            try? await Task.sleep(for: .milliseconds(450))
            guard !Task.isCancelled else { return }
            let answer = await AppModel.authMethods(forServer: server)
            guard !Task.isCancelled else { return }
            withAnimation(.easeOut(duration: 0.2)) { methods = answer }
        }
    }

    /// Sign-in through the providers the server's admin configured.
    ///
    /// Below the password form, never instead of it: username and password is
    /// the default, and is what still works on the day the identity provider
    /// is down. Each button is named by the server (`display_name`) — the app
    /// knows no provider names of its own.
    private func otherSignIns(_ providers: [OIDCProviderInfo]) -> some View {
        VStack(spacing: 12) {
            HStack(spacing: 12) {
                Rectangle().fill(Theme.hairline).frame(height: 1)
                Text("or")
                    .font(.footnote)
                    .foregroundStyle(Theme.tertiaryText)
                Rectangle().fill(Theme.hairline).frame(height: 1)
            }
            .accessibilityHidden(true)

            ForEach(providers) { provider in
                Button {
                    Task { await signIn(with: provider) }
                } label: {
                    HStack(spacing: 8) {
                        if signingInWith == provider.name {
                            ProgressView().controlSize(.small)
                        } else {
                            Image(systemName: "person.badge.key")
                        }
                        Text("Continue with \(provider.displayName)")
                            .fontWeight(.medium)
                    }
                    .frame(maxWidth: .infinity)
                    .frame(minHeight: 30)
                }
                .buttonStyle(.bordered)
                .controlSize(.large)
                .disabled(signingInWith != nil || isSubmitting)
                .accessibilityLabel("Sign in with \(provider.displayName)")
            }
        }
        .transition(.opacity)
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
                SecureField("password", text: $password)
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

    /// Signs in through an OIDC provider, in the system's authentication
    /// browser.
    ///
    /// The browser opens myTunes's own start URL, not the provider's: the
    /// server holds the client secret and talks to the provider, and all that
    /// comes back here is a one-time code that only this attempt's PKCE
    /// verifier can redeem. See OIDCSignIn.swift.
    private func signIn(with provider: OIDCProviderInfo) async {
        guard let url = AppModel.serverURL(for: server) else {
            errorMessage = "Enter the server address first."
            return
        }
        let pkce = OIDCSignIn.PKCE()
        signingInWith = provider.name
        errorMessage = nil
        focus = nil
        defer { signingInWith = nil }

        do {
            let callback = try await webAuthenticationSession.authenticate(
                using: OIDCSignIn.startURL(server: url, provider: provider.name, pkce: pkce),
                callback: .customScheme(OIDCSignIn.callbackScheme),
                additionalHeaderFields: [:]
            )
            try await app.completeOIDCSignIn(server: url, callback: callback, pkce: pkce)
        } catch is CancellationError {
            // Backed out, in the browser or at the provider. Not an error
            // worth a red message: they know, they did it.
        } catch let error as ASWebAuthenticationSessionError where error.code == .canceledLogin {
            // Same, from the system browser sheet's own Cancel.
        } catch {
            errorMessage = (error as? LocalizedError)?.errorDescription ?? error.localizedDescription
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
