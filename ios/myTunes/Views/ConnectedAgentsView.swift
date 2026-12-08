//
//  ConnectedAgentsView.swift
//  myTunes
//
//  The AI agents this account has connected over MCP (docs/API.md §16), and
//  how to connect one.
//
//  An agent acts as the account that connected it, with exactly what that
//  account can do in the app — so this screen is every account's, children
//  included. Disconnecting is immediate: the agent's tokens stop working on its
//  next call.
//

import SwiftUI

struct ConnectedAgentsView: View {
    @Environment(AppModel.self) private var app

    @State private var agents: [ConnectedAgent] = []
    @State private var isLoading = true
    @State private var errorMessage: String?
    @State private var pendingDisconnect: ConnectedAgent?
    @State private var copied = false

    /// What to paste into an agent's "add connector" box.
    private var mcpURL: String? {
        guard let server = app.serverURL else { return nil }
        return server.appending(path: "mcp").absoluteString
    }

    var body: some View {
        List {
            if let mcpURL {
                Section {
                    HStack {
                        Text(mcpURL)
                            .font(.callout.monospaced())
                            .foregroundStyle(Theme.primaryText)
                            .textSelection(.enabled)
                            .lineLimit(1)
                            .truncationMode(.middle)
                        Spacer()
                        Button(copied ? "Copied" : "Copy") {
                            copyToPasteboard(mcpURL)
                            copied = true
                        }
                        .buttonStyle(.borderless)
                    }
                } header: {
                    Text("Connect an agent")
                } footer: {
                    Text(
                        "Add this address as a connector in Claude or another MCP client. It will open a "
                        + "myTunes sign-in page; once you allow it, the agent can search, add to Wanted and organise "
                        + "music as you, with what your account can do."
                    )
                }
            }

            Section {
                if !isLoading && agents.isEmpty {
                    Text("No agents connected.")
                        .foregroundStyle(Theme.secondaryText)
                }
                ForEach(agents) { agent in
                    HStack(spacing: 12) {
                        Image(systemName: "sparkles")
                            .frame(width: 24)
                            .foregroundStyle(Theme.accent)
                        VStack(alignment: .leading, spacing: 2) {
                            Text(agent.name).foregroundStyle(Theme.primaryText)
                            Text(detail(agent))
                                .font(.caption)
                                .foregroundStyle(Theme.tertiaryText)
                        }
                        Spacer()
                        Button("Disconnect", role: .destructive) { pendingDisconnect = agent }
                            .buttonStyle(.borderless)
                    }
                    .accessibilityElement(children: .combine)
                }
            } header: {
                Text("Connected")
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
        .navigationTitle("Connected Agents")
        .overlay { if isLoading && agents.isEmpty { ProgressView() } }
        .task { await load() }
        .refreshable { await load() }
        // On the screen, not the row: see deleteTrackConfirmation for why a
        // row is not a stable place to present from.
        .alert(
            "Disconnect \(pendingDisconnect?.name ?? "this agent")?",
            isPresented: Binding(
                get: { pendingDisconnect != nil },
                set: { if !$0 { pendingDisconnect = nil } }
            ),
            presenting: pendingDisconnect
        ) { agent in
            Button("Disconnect", role: .destructive) { Task { await disconnect(agent) } }
            Button("Cancel", role: .cancel) { pendingDisconnect = nil }
        } message: { _ in
            Text("It stops working at once. You can connect it again later.")
        }
    }

    private func detail(_ agent: ConnectedAgent) -> String {
        if let last = agent.lastUsedAt {
            return "Last used \(last.formatted(.relative(presentation: .named)))"
        }
        if let created = agent.createdAt {
            return "Connected \(created.formatted(.relative(presentation: .named)))"
        }
        return "Connected"
    }

    private func load() async {
        guard let api = app.agentsAPI else { isLoading = false; return }
        do {
            agents = try await api.connectedAgents()
            errorMessage = nil
        } catch {
            errorMessage = (error as? LocalizedError)?.errorDescription ?? error.localizedDescription
        }
        isLoading = false
    }

    private func disconnect(_ agent: ConnectedAgent) async {
        guard let api = app.agentsAPI else { return }
        do {
            try await api.disconnectAgent(id: agent.id)
            agents.removeAll { $0.id == agent.id }
        } catch {
            errorMessage = (error as? LocalizedError)?.errorDescription ?? error.localizedDescription
        }
    }
}
