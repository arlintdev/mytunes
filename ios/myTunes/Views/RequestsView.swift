//
//  RequestsView.swift
//  myTunes
//
//  Live request status. Unrecognised statuses render as "Queued" (the contract
//  requires clients to treat them as `pending`), so a backend that adds a state
//  cannot break this screen.
//

import SwiftUI

struct RequestsView: View {
    @Environment(AppModel.self) private var app
    @State private var model: RequestsViewModel?
    @State private var pendingCancellation: MusicRequest?

    var body: some View {
        NavigationStack {
            Group {
                if let model {
                    content(model)
                } else {
                    ProgressView().frame(maxWidth: .infinity, maxHeight: .infinity)
                }
            }
            .myTunesBackground()
            .navigationTitle("Requests")
            .navigationDestination(for: Album.self) { AlbumDetailView(album: $0) }
            .toolbar {
                if let model {
                    ToolbarItem(placement: .topBarTrailing) {
                        Menu {
                            Picker("Filter", selection: Binding(
                                get: { model.statusFilter },
                                set: { model.statusFilter = $0 }
                            )) {
                                Text("All").tag(RequestStatus?.none)
                                ForEach(RequestStatus.allCases, id: \.self) { status in
                                    Text(status.label).tag(RequestStatus?.some(status))
                                }
                            }
                        } label: {
                            Label("Filter", systemImage: "line.3.horizontal.decrease.circle")
                        }
                        .accessibilityLabel("Filter requests by status")
                    }
                }
            }
            .confirmationDialog(
                "Cancel this request?",
                isPresented: Binding(
                    get: { pendingCancellation != nil },
                    set: { if !$0 { pendingCancellation = nil } }
                ),
                titleVisibility: .visible,
                presenting: pendingCancellation
            ) { request in
                Button("Cancel \(request.title)", role: .destructive) {
                    Task { await model?.cancel(request) }
                    pendingCancellation = nil
                }
                Button("Keep It", role: .cancel) { pendingCancellation = nil }
            } message: { request in
                Text("The server will stop looking for \(request.title).")
            }
        }
        .task {
            if model == nil { model = RequestsViewModel(api: app.api) }
            await model?.load()
            model?.startPolling()
        }
        .onDisappear { model?.stopPolling() }
    }

    @ViewBuilder
    private func content(_ model: RequestsViewModel) -> some View {
        List {
            if let error = model.errorMessage {
                Section {
                    InlineErrorView(message: error) { Task { await model.reload() } }
                }
                .listRowBackground(Theme.background)
            }

            if model.isLoading && !model.hasLoadedOnce {
                Section {
                    HStack(spacing: 10) {
                        ProgressView()
                        Text("Loading requests…").foregroundStyle(Theme.secondaryText)
                    }
                    .frame(maxWidth: .infinity, alignment: .center)
                    .padding(.vertical, 24)
                }
                .listRowBackground(Theme.background)
            } else if model.filtered.isEmpty {
                Section {
                    EmptyStateView(
                        icon: "tray",
                        title: model.requests.isEmpty ? "No requests" : "Nothing matches",
                        message: model.requests.isEmpty
                            ? "Search for an album and tap Request. Its progress shows up here."
                            : "No request has that status right now."
                    )
                }
                .listRowBackground(Theme.background)
            } else {
                if model.statusFilter == nil {
                    if !model.openRequests.isEmpty {
                        section("In progress", model.openRequests, model)
                    }
                    if !model.settledRequests.isEmpty {
                        section("Finished", model.settledRequests, model)
                    }
                } else {
                    section(model.statusFilter?.label ?? "Requests", model.filtered, model)
                }
            }
        }
        .listStyle(.insetGrouped)
        .scrollContentBackground(.hidden)
        .refreshable { await model.reload() }
        .animation(.easeInOut(duration: 0.25), value: model.requests)
    }

    private func section(
        _ title: String, _ requests: [MusicRequest], _ model: RequestsViewModel
    ) -> some View {
        Section {
            ForEach(requests) { request in
                RequestRow(request: request)
                    .listRowBackground(Theme.surface)
                    .swipeActions(edge: .trailing, allowsFullSwipe: false) {
                        if request.status.isCancellable {
                            Button(role: .destructive) {
                                pendingCancellation = request
                            } label: {
                                Label("Cancel", systemImage: "xmark.circle")
                            }
                        }
                    }
                    .contextMenu {
                        if request.status.isCancellable {
                            Button("Cancel Request", systemImage: "xmark.circle", role: .destructive) {
                                pendingCancellation = request
                            }
                        }
                    }
            }
        } header: {
            Text(title).foregroundStyle(Theme.tertiaryText)
        }
    }
}

// MARK: - Request row

struct RequestRow: View {
    let request: MusicRequest

    var body: some View {
        VStack(alignment: .leading, spacing: 10) {
            HStack(spacing: 12) {
                ArtworkView(
                    source: .path(request.artURL),
                    seed: "\(request.artist ?? "") \(request.title)",
                    size: .sm,
                    cornerRadius: 6
                )
                .frame(width: 50, height: 50)

                VStack(alignment: .leading, spacing: 3) {
                    Text(request.title)
                        .font(.body.weight(.medium))
                        .foregroundStyle(Theme.primaryText)
                        .lineLimit(1)
                    if let artist = request.artist {
                        Text(artist + (request.year.map { " · \($0)" } ?? ""))
                            .font(.caption)
                            .foregroundStyle(Theme.secondaryText)
                            .lineLimit(1)
                    }
                }

                Spacer(minLength: 4)
                StatusChip(status: request.status)
            }

            if request.status == .downloading, let progress = request.progress {
                VStack(alignment: .leading, spacing: 4) {
                    ProgressView(value: min(max(progress, 0), 1))
                        .tint(Theme.accent)
                    HStack {
                        if let detail = request.statusDetail {
                            Text(detail)
                        }
                        Spacer()
                        Text("\(Int((min(max(progress, 0), 1)) * 100))%")
                            .monospacedDigit()
                    }
                    .font(.caption2)
                    .foregroundStyle(Theme.tertiaryText)
                }
                .accessibilityElement(children: .ignore)
                .accessibilityLabel("Downloading")
                .accessibilityValue("\(Int(progress * 100)) percent. \(request.statusDetail ?? "")")
            } else if let detail = request.statusDetail, request.status != .available {
                Text(detail)
                    .font(.caption2)
                    .foregroundStyle(Theme.tertiaryText)
            }

            if let error = request.error {
                Text(error)
                    .font(.caption2)
                    .foregroundStyle(.red.opacity(0.9))
                    .fixedSize(horizontal: false, vertical: true)
            }

            if request.status == .available, let albumID = request.albumID {
                NavigationLink(value: albumStub(albumID)) {
                    Label("Open in Library", systemImage: "arrow.forward.circle")
                        .font(.caption.weight(.semibold))
                }
                .buttonStyle(.bordered)
                .buttonBorderShape(.capsule)
                .controlSize(.small)
            }
        }
        .padding(.vertical, 4)
        .accessibilityElement(children: .contain)
        .accessibilityLabel(spokenSummary)
    }

    private func albumStub(_ id: Int) -> Album {
        Album(
            id: id,
            artistID: 0,
            artist: request.artist ?? "",
            title: request.title,
            year: request.year,
            trackCount: 0,
            durationS: 0
        )
    }

    private var spokenSummary: String {
        var parts = [request.title]
        if let artist = request.artist { parts.append(artist) }
        parts.append(request.status.label)
        if request.status == .downloading, let progress = request.progress {
            parts.append("\(Int(progress * 100)) percent")
        }
        if let error = request.error { parts.append(error) }
        return parts.joined(separator: ", ")
    }
}
