//
//  LockView.swift
//  myTunes
//
//  Shown when there is a stored session the Keychain will not release until the
//  device owner has been verified. Offers the biometric prompt, and a way out
//  to the password form, which is the last fallback.
//

import SwiftUI

struct LockView: View {
    @Environment(AppModel.self) private var app
    @State private var isAuthenticating = false
    /// Only the first attempt is automatic. After that the user taps, so the
    /// prompt never loops at them.
    @State private var hasTriedAutomatically = false

    private var method: BiometricLock.Availability { app.biometrics }

    var body: some View {
        VStack(spacing: 26) {
            Spacer()

            Image(systemName: method.symbol)
                .font(.system(size: 64, weight: .light))
                .foregroundStyle(Theme.accentGradient)
                .accessibilityHidden(true)

            VStack(spacing: 8) {
                Text("myTunes is locked")
                    .font(.title2.bold())
                    .foregroundStyle(Theme.primaryText)
                Text(subtitle)
                    .font(.subheadline)
                    .foregroundStyle(Theme.secondaryText)
                    .multilineTextAlignment(.center)
                    .fixedSize(horizontal: false, vertical: true)
            }
            .padding(.horizontal, 32)

            if let message = app.unlockMessage {
                Label(message, systemImage: "exclamationmark.triangle.fill")
                    .font(.footnote)
                    .foregroundStyle(Theme.accent)
                    .multilineTextAlignment(.center)
                    .fixedSize(horizontal: false, vertical: true)
                    .padding(.horizontal, 32)
            }

            Spacer()

            VStack(spacing: 14) {
                Button {
                    Task { await authenticate() }
                } label: {
                    HStack(spacing: 8) {
                        if isAuthenticating {
                            ProgressView().controlSize(.small).tint(.white)
                        }
                        Text("Unlock with \(method.label)")
                            .fontWeight(.semibold)
                    }
                    .frame(maxWidth: .infinity)
                    .frame(minHeight: 30)
                }
                .buttonStyle(.borderedProminent)
                .controlSize(.large)
                .disabled(isAuthenticating || method == .unavailable)

                Button("Use Password Instead") {
                    Task { await app.signOut() }
                }
                .font(.subheadline)
                .foregroundStyle(Theme.secondaryText)
                .accessibilityHint("Signs out and asks for your username and password")
            }
            .padding(.horizontal, 32)
            .padding(.bottom, 40)
        }
        .frame(maxWidth: 520)
        .frame(maxWidth: .infinity, maxHeight: .infinity)
        .myTunesBackground()
        .task {
            guard !hasTriedAutomatically else { return }
            hasTriedAutomatically = true
            await authenticate()
        }
    }

    private var subtitle: String {
        switch method {
        case .faceID, .touchID, .opticID:
            BiometricLock.isKeychainTheGate
                ? "Your sign-in is kept in the Keychain and released only to you. "
                    + "Unlock with \(method.label) to carry on where you left off."
                : "Your sign-in is kept in the login keychain. Unlock with "
                    + "\(method.label) to carry on where you left off."
        case .passcodeOnly:
            "Your sign-in is kept in the Keychain. Enter this \(Platform.deviceName)'s "
                + "\(BiometricLock.Availability.fallbackName) to carry on."
        case .unavailable:
            "This \(Platform.deviceName) can no longer verify who you are, so myTunes needs "
                + "your password again."
        }
    }

    private func authenticate() async {
        guard !isAuthenticating else { return }
        isAuthenticating = true
        await app.unlock()
        isAuthenticating = false
    }
}
