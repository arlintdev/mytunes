//
//  FamilyViews.swift
//  myTunes
//
//  The admin's side of family accounts: creating accounts, and deciding what
//  each child can see (docs/API.md §14).
//
//  Nothing here is reachable by anyone but an admin — every entry point is
//  gated on `app.familyAdmin`, which is nil for everyone else — and nothing
//  here is the security boundary either. The server enforces every limit; these
//  screens only decide what to offer.
//

import SwiftUI

// MARK: - Sharing

/// Something that can be shared, as a share sheet needs to describe it.
struct ShareTarget: Identifiable, Hashable {
    let kind: ShareKind
    let id: Int
    let title: String

    /// Adults already see the whole library, so a song or an album is only
    /// ever shared with a child. A playlist can go to anyone.
    func eligible(_ account: Account, me: Int?) -> Bool {
        if account.id == me { return false }
        return kind == .playlist || account.role == .child
    }

    var noun: String {
        switch kind {
        case .album: "album"
        case .track: "song"
        case .playlist: "playlist"
        }
    }
}

/// Who has this: a checklist of accounts, each a toggle that shares or
/// unshares immediately.
///
/// Immediate rather than a Save button because each row is a separate,
/// independently reversible fact, and a sheet that can be dismissed with
/// unsaved checkmarks invites the question of whether it worked.
struct ShareSheet: View {
    let target: ShareTarget

    @Environment(AppModel.self) private var app
    @Environment(\.dismiss) private var dismiss

    @State private var accounts: [Account] = []
    @State private var sharedWith: Set<Int> = []
    @State private var working: Set<Int> = []
    @State private var isLoading = true
    @State private var errorMessage: String?

    private var eligible: [Account] {
        accounts.filter { target.eligible($0, me: app.currentUser?.id) }
    }

    var body: some View {
        NavigationStack {
            Group {
                if isLoading {
                    ProgressView().frame(maxWidth: .infinity, maxHeight: .infinity)
                } else if eligible.isEmpty {
                    EmptyStateView(
                        icon: "figure.child",
                        title: target.kind == .playlist ? "No one to share with" : "No child accounts",
                        message: target.kind == .playlist
                            ? "Add an account under Settings › Family first."
                            : "Adults already see the whole library. Add a child account under "
                                + "Settings › Family to share music with them."
                    )
                } else {
                    List {
                        Section {
                            ForEach(eligible) { account in
                                row(account)
                            }
                        } footer: {
                            Text(footer)
                        }
                        .listRowBackground(Theme.surface)
                    }
                    .scrollContentBackground(.hidden)
                }
            }
            .myTunesBackground()
            .navigationTitle("Share “\(target.title)”")
            .compactNavigationTitle()
            .toolbar {
                ToolbarItem(placement: .confirmationAction) {
                    Button("Done") { dismiss() }
                }
            }
            .overlay(alignment: .bottom) {
                if let errorMessage {
                    Text(errorMessage)
                        .font(.footnote)
                        .padding(10)
                        .background(Color.red.opacity(0.25), in: .rect(cornerRadius: 10))
                        .padding()
                }
            }
        }
        .task { await load() }
    }

    private var footer: String {
        switch target.kind {
        case .playlist:
            "A shared playlist appears in their Playlists. They can play it but not change it, "
                + "and songs you add to it later reach them too."
        case .album:
            "A child sees every song on this album, and nothing else you have not shared."
        case .track:
            "A child sees this one song, and nothing else from its album."
        }
    }

    private func row(_ account: Account) -> some View {
        let isOn = sharedWith.contains(account.id)
        return Button {
            Task { await toggle(account) }
        } label: {
            HStack(spacing: 12) {
                Image(systemName: account.role.systemImage)
                    .frame(width: 24)
                    .foregroundStyle(Theme.secondaryText)
                VStack(alignment: .leading, spacing: 1) {
                    Text(account.displayName)
                        .foregroundStyle(Theme.primaryText)
                    Text(account.role.title)
                        .font(.caption)
                        .foregroundStyle(Theme.tertiaryText)
                }
                Spacer()
                if working.contains(account.id) {
                    ProgressView().controlSize(.small)
                } else {
                    Image(systemName: isOn ? "checkmark.circle.fill" : "circle")
                        .font(.title3)
                        .foregroundStyle(isOn ? Theme.accent : Theme.tertiaryText)
                }
            }
            .contentShape(.rect)
        }
        .buttonStyle(.plain)
        .disabled(working.contains(account.id))
        .accessibilityLabel(account.displayName)
        .accessibilityValue(isOn ? "Shared" : "Not shared")
    }

    private func load() async {
        guard let admin = app.familyAdmin else { return }
        do {
            async let list = admin.accounts()
            async let who = admin.sharedWith(target.kind, id: target.id)
            accounts = try await list
            sharedWith = try await who
        } catch {
            errorMessage = (error as? LocalizedError)?.errorDescription ?? error.localizedDescription
        }
        isLoading = false
    }

    private func toggle(_ account: Account) async {
        guard let admin = app.familyAdmin else { return }
        working.insert(account.id)
        defer { working.remove(account.id) }
        errorMessage = nil
        do {
            if sharedWith.contains(account.id) {
                try await admin.unshare(target.kind, id: target.id, from: account.id)
                sharedWith.remove(account.id)
            } else {
                try await admin.share(target.kind, id: target.id, with: account.id)
                sharedWith.insert(account.id)
            }
        } catch {
            errorMessage = (error as? LocalizedError)?.errorDescription ?? error.localizedDescription
        }
    }
}

// MARK: - The account list

struct FamilyView: View {
    @Environment(AppModel.self) private var app

    @State private var accounts: [Account] = []
    @State private var isLoading = true
    @State private var errorMessage: String?
    @State private var creating = false

    var body: some View {
        List {
            if let errorMessage {
                Section {
                    Label(errorMessage, systemImage: "exclamationmark.triangle")
                        .foregroundStyle(.orange)
                        .font(.footnote)
                }
            }
            ForEach(Role.allCases) { role in
                let group = accounts.filter { $0.role == role }
                if !group.isEmpty {
                    Section(sectionTitle(role)) {
                        ForEach(group) { account in
                            NavigationLink {
                                AccountDetailView(accountID: account.id, onChange: { Task { await load() } })
                            } label: {
                                AccountRow(account: account, isMe: account.id == app.currentUser?.id)
                            }
                        }
                    }
                }
            }
            Section {
                Button {
                    creating = true
                } label: {
                    Label("Add Account", systemImage: "person.badge.plus")
                }
            } footer: {
                Text(
                    "Children see only the music you share with them — from an album, a song or a "
                    + "playlist, using Share with… — and cannot search, add to Wanted or delete. "
                    + "Adults see the whole library."
                )
            }
        }
        .groupedSectionsListStyle()
        .scrollContentBackground(.hidden)
        .myTunesBackground()
        .navigationTitle("Family")
        .overlay {
            if isLoading && accounts.isEmpty { ProgressView() }
        }
        .refreshable { await load() }
        .task { await load() }
        .sheet(isPresented: $creating) {
            AccountEditor { _ in Task { await load() } }
        }
    }

    private func sectionTitle(_ role: Role) -> String {
        switch role {
        case .admin: "Admins"
        case .member: "Adults"
        case .child: "Children"
        }
    }

    private func load() async {
        guard let admin = app.familyAdmin else { return }
        do {
            accounts = try await admin.accounts()
            errorMessage = nil
        } catch {
            errorMessage = (error as? LocalizedError)?.errorDescription ?? error.localizedDescription
        }
        isLoading = false
    }
}

private struct AccountRow: View {
    let account: Account
    let isMe: Bool

    var body: some View {
        HStack(spacing: 12) {
            Image(systemName: account.role.systemImage)
                .frame(width: 26)
                .foregroundStyle(account.role == .child ? Theme.accent : Theme.secondaryText)
            VStack(alignment: .leading, spacing: 2) {
                Text(isMe ? "\(account.displayName) (you)" : account.displayName)
                    .foregroundStyle(Theme.primaryText)
                Text(detail)
                    .font(.caption)
                    .foregroundStyle(Theme.tertiaryText)
                    .lineLimit(1)
            }
        }
        .accessibilityElement(children: .combine)
    }

    private var detail: String {
        var parts = ["@\(account.username)"]
        if account.role == .child {
            parts.append(account.shares == 1 ? "1 thing shared" : "\(account.shares) things shared")
        }
        if !account.identities.isEmpty {
            parts.append(account.identities.joined(separator: ", "))
        }
        return parts.joined(separator: " · ")
    }
}

// MARK: - Creating an account

struct AccountEditor: View {
    let onCreated: (User) -> Void

    @Environment(AppModel.self) private var app
    @Environment(\.dismiss) private var dismiss

    @State private var username = ""
    @State private var displayName = ""
    @State private var role: Role = .child
    @State private var password = ""
    @State private var email = ""
    @State private var isSaving = false
    @State private var errorMessage: String?

    var body: some View {
        NavigationStack {
            Form {
                Section {
                    TextField("username", text: $username)
                        .usernameEntry()
                    TextField("Display name (optional)", text: $displayName)
                } header: {
                    Text("Name")
                } footer: {
                    Text("Letters, digits, dots, dashes and underscores.")
                }

                Section("Kind of account") {
                    Picker("Kind", selection: $role) {
                        ForEach(Role.allCases) { r in
                            Label(r.title, systemImage: r.systemImage).tag(r)
                        }
                    }
                    .pickerStyle(.inline)
                    .labelsHidden()
                    Text(role.summary)
                        .font(.footnote)
                        .foregroundStyle(Theme.secondaryText)
                }

                Section {
                    SecureField("password", text: $password)
                        .textContentType(.newPassword)
                    TextField("Email (optional)", text: $email)
                        .serverAddressEntry()
                        .textContentType(.emailAddress)
                } header: {
                    Text("Signing in")
                } footer: {
                    // Says what the email is for, because otherwise it reads
                    // like something the server will send mail to.
                    Text(
                        "At least 8 characters. Add the email they use with a sign-in provider "
                        + "(like Google) and they can tap “Continue with …” instead of typing a password."
                    )
                }

                if let errorMessage {
                    Section {
                        Label(errorMessage, systemImage: "exclamationmark.triangle")
                            .foregroundStyle(.orange)
                    }
                }
            }
            .navigationTitle("New Account")
            .compactNavigationTitle()
            .toolbar {
                ToolbarItem(placement: .cancellationAction) {
                    Button("Cancel") { dismiss() }
                }
                ToolbarItem(placement: .confirmationAction) {
                    if isSaving {
                        ProgressView()
                    } else {
                        Button("Create") { Task { await save() } }
                            .disabled(!canSave)
                    }
                }
            }
        }
    }

    private var canSave: Bool {
        let name = username.trimmingCharacters(in: .whitespaces)
        let hasEmail = !email.trimmingCharacters(in: .whitespaces).isEmpty
        return name.count >= 2 && (password.count >= 8 || (password.isEmpty && hasEmail))
    }

    private func save() async {
        guard let admin = app.familyAdmin else { return }
        isSaving = true
        errorMessage = nil
        defer { isSaving = false }
        let trimmedEmail = email.trimmingCharacters(in: .whitespaces)
        do {
            let user = try await admin.createAccount(AccountDraft(
                username: username.trimmingCharacters(in: .whitespaces),
                displayName: displayName.trimmingCharacters(in: .whitespaces),
                role: role,
                password: password.isEmpty ? nil : password,
                email: trimmedEmail.isEmpty ? nil : trimmedEmail
            ))
            onCreated(user)
            dismiss()
        } catch {
            errorMessage = (error as? LocalizedError)?.errorDescription ?? error.localizedDescription
        }
    }
}

// MARK: - One account

struct AccountDetailView: View {
    let accountID: Int
    let onChange: () -> Void

    @Environment(AppModel.self) private var app
    @Environment(\.dismiss) private var dismiss

    @State private var account: Account?
    @State private var shares: [AccountShare] = []
    @State private var errorMessage: String?
    @State private var newPassword = ""
    @State private var showingPasswordReset = false
    @State private var confirmingDelete = false
    @State private var isWorking = false

    private var isMe: Bool { accountID == app.currentUser?.id }

    var body: some View {
        List {
            if let account {
                Section {
                    LabeledContent("Username", value: "@\(account.username)")
                    LabeledContent("Name", value: account.displayName)
                    if let email = account.email, !email.isEmpty {
                        LabeledContent("Email", value: email)
                    }
                }

                Section {
                    Picker("Kind of account", selection: Binding(
                        get: { account.role },
                        set: { newRole in Task { await setRole(newRole) } }
                    )) {
                        ForEach(Role.allCases) { r in
                            Text(r.title).tag(r)
                        }
                    }
                    .disabled(isWorking)
                } footer: {
                    Text(account.role.summary)
                }

                if account.role == .child {
                    sharesSection
                }

                Section("Signing in") {
                    Button("Reset Password…") { showingPasswordReset = true }
                    if !account.hasPassword {
                        Text("No password set — signs in through a provider only.")
                            .font(.footnote)
                            .foregroundStyle(Theme.secondaryText)
                    }
                    ForEach(account.identities, id: \.self) { provider in
                        HStack {
                            Label(provider, systemImage: "person.badge.key")
                            Spacer()
                            Button("Unlink", role: .destructive) {
                                Task { await unlink(provider) }
                            }
                            .buttonStyle(.borderless)
                        }
                    }
                }

                if !isMe {
                    Section {
                        Button("Delete Account", role: .destructive) { confirmingDelete = true }
                    } footer: {
                        Text("Their playlists, favourites and history go with them. The music stays.")
                    }
                }
            }

            if let errorMessage {
                Section {
                    Label(errorMessage, systemImage: "exclamationmark.triangle")
                        .foregroundStyle(.orange)
                        .font(.footnote)
                }
            }
        }
        .groupedSectionsListStyle()
        .scrollContentBackground(.hidden)
        .myTunesBackground()
        .navigationTitle(account?.displayName ?? "Account")
        .compactNavigationTitle()
        .task { await load() }
        .refreshable { await load() }
        .alert("Reset Password", isPresented: $showingPasswordReset) {
            SecureField("password", text: $newPassword)
            Button("Reset") { Task { await resetPassword() } }
            Button("Cancel", role: .cancel) { newPassword = "" }
        } message: {
            Text("At least 8 characters. They will be signed out everywhere.")
        }
        .alert(
            "Delete \(account?.displayName ?? "this account")?",
            isPresented: $confirmingDelete
        ) {
            Button("Delete Account", role: .destructive) { Task { await deleteAccount() } }
            Button("Cancel", role: .cancel) {}
        } message: {
            Text("Their playlists, favourites and history are removed. The music in the library stays.")
        }
    }

    private var sharesSection: some View {
        Section {
            if shares.isEmpty {
                Text("Nothing shared yet. Use Share with… on an album, a song or a playlist.")
                    .font(.footnote)
                    .foregroundStyle(Theme.secondaryText)
            }
            ForEach(shares) { share in
                HStack(spacing: 12) {
                    Image(systemName: icon(share.kind))
                        .frame(width: 22)
                        .foregroundStyle(Theme.secondaryText)
                    VStack(alignment: .leading, spacing: 1) {
                        Text(share.title).foregroundStyle(Theme.primaryText)
                        if let subtitle = share.subtitle, !subtitle.isEmpty {
                            Text(subtitle).font(.caption).foregroundStyle(Theme.tertiaryText)
                        }
                    }
                }
                .swipeActions {
                    Button("Unshare", role: .destructive) {
                        Task { await unshare(share) }
                    }
                }
                .contextMenu {
                    Button("Unshare", systemImage: "minus.circle", role: .destructive) {
                        Task { await unshare(share) }
                    }
                }
            }
        } header: {
            Text("Shared music")
        } footer: {
            Text("This is everything they can see in the library.")
        }
    }

    private func icon(_ kind: ShareKind) -> String {
        switch kind {
        case .album: "square.stack"
        case .track: "music.note"
        case .playlist: "music.note.list"
        }
    }

    // MARK: Actions

    private func load() async {
        guard let admin = app.familyAdmin else { return }
        do {
            account = try await admin.accounts().first { $0.id == accountID }
            if account?.role == .child {
                shares = try await admin.shares(accountID: accountID)
            }
            errorMessage = nil
        } catch {
            errorMessage = message(error)
        }
    }

    private func setRole(_ role: Role) async {
        guard let admin = app.familyAdmin else { return }
        isWorking = true
        defer { isWorking = false }
        do {
            _ = try await admin.updateAccount(id: accountID, AccountChange(role: role))
            await load()
            onChange()
        } catch {
            errorMessage = message(error)
        }
    }

    private func resetPassword() async {
        guard let admin = app.familyAdmin else { return }
        defer { newPassword = "" }
        do {
            _ = try await admin.updateAccount(id: accountID, AccountChange(password: newPassword))
            errorMessage = nil
            app.banner = "Password reset. They have been signed out."
        } catch {
            errorMessage = message(error)
        }
    }

    private func unlink(_ provider: String) async {
        guard let admin = app.familyAdmin else { return }
        do {
            try await admin.unlinkIdentity(accountID: accountID, provider: provider)
            await load()
            onChange()
        } catch {
            errorMessage = message(error)
        }
    }

    private func unshare(_ share: AccountShare) async {
        guard let admin = app.familyAdmin else { return }
        do {
            try await admin.unshare(share.kind, id: share.targetID, from: accountID)
            shares.removeAll { $0.id == share.id }
            onChange()
        } catch {
            errorMessage = message(error)
        }
    }

    private func deleteAccount() async {
        guard let admin = app.familyAdmin else { return }
        do {
            try await admin.deleteAccount(id: accountID)
            onChange()
            dismiss()
        } catch {
            errorMessage = message(error)
        }
    }

    private func message(_ error: Error) -> String {
        (error as? LocalizedError)?.errorDescription ?? error.localizedDescription
    }
}
