//
//  Platform.swift
//  myTunes
//
//  The handful of places where iOS and macOS spell the same idea differently,
//  collected here so no screen has to branch on the platform itself.
//
//  Every `#if` that the Mac port needed in the view layer lives in this file.
//  That is deliberate: a shared screen says `placement: .barTrailing` and
//  `.compactNavigationTitle()`, which read the same on both platforms, and the
//  one place that knows iOS has a navigation bar and macOS has a toolbar is
//  here. The alternative — a conditional in every screen — makes every screen
//  a platform file, and the point of the Mac target is that they are not.
//
//  What is *not* here: anything that would pretend a platform can do something
//  it cannot. There is no fake navigation bar on macOS and no fake keyboard
//  type. Where a thing does not exist, the modifier resolves to the view
//  unchanged.
//

import SwiftUI
#if os(macOS)
import AppKit
#else
import UIKit
#endif

// MARK: - Which machine this is

enum Platform {

    /// What to call this machine in copy the user reads. "Kept on this iPhone"
    /// is wrong on a Mac, and "this device" is what an app says when nobody
    /// decided.
    static var deviceName: String {
        #if os(macOS)
        "Mac"
        #else
        "iPhone"
        #endif
    }

    /// Whether a list has an edit mode to be put into.
    ///
    /// Drives whether a screen offers an Edit/Reorder button at all. The
    /// `rowEditing` modifier below already compiles to nothing on macOS, but a
    /// button that toggles a state nothing reads is worse than no button: it
    /// looks like a feature and does nothing. A Mac list reorders by dragging
    /// a row at any time, so there is nothing to turn on.
    static var hasListEditMode: Bool {
        #if os(macOS)
        false
        #else
        true
        #endif
    }

    /// The Keychain, under the name the platform's own documentation uses.
    static var keychainName: String {
        #if os(macOS)
        "macOS Keychain"
        #else
        "iOS Keychain"
        #endif
    }
}

// MARK: - Toolbar placement

extension ToolbarItemPlacement {

    /// The trailing end of the navigation bar on iOS; the trailing end of the
    /// window toolbar on macOS, which has no bar to be at the top of.
    static var barTrailing: ToolbarItemPlacement {
        #if os(macOS)
        .automatic
        #else
        .topBarTrailing
        #endif
    }

    /// The leading end of the same.
    static var barLeading: ToolbarItemPlacement {
        #if os(macOS)
        .navigation
        #else
        .topBarLeading
        #endif
    }
}

// MARK: - Navigation chrome

extension View {

    /// A small inline title rather than a large one — on the platform that has
    /// two sizes of title. A Mac window title is a Mac window title.
    func compactNavigationTitle() -> some View {
        #if os(macOS)
        self
        #else
        navigationBarTitleDisplayMode(.inline)
        #endif
    }

    /// A search field: in the navigation bar's drawer on iOS, in the window
    /// toolbar on macOS.
    ///
    /// `alwaysVisible` is the iOS distinction between a field that hides as
    /// the list scrolls and one that does not; macOS has nowhere for it to go,
    /// so it has no opinion.
    func librarySearchable(
        text: Binding<String>,
        prompt: String,
        alwaysVisible: Bool = false
    ) -> some View {
        #if os(macOS)
        searchable(text: text, placement: .automatic, prompt: prompt)
        #else
        searchable(
            text: text,
            placement: .navigationBarDrawer(displayMode: alwaysVisible ? .always : .automatic),
            prompt: prompt
        )
        #endif
    }

    /// Grouped sections of a settings-like list. `.insetGrouped` is an iOS
    /// style; `.inset` is its Mac counterpart.
    func groupedSectionsListStyle() -> some View {
        #if os(macOS)
        listStyle(.inset)
        #else
        listStyle(.insetGrouped)
        #endif
    }

    /// Puts a list into edit mode, where that is a mode a list can be in.
    ///
    /// macOS has no `EditMode` and needs none: a Mac list reorders by dragging
    /// a row at any time and deletes from its context menu, so the Edit button
    /// that drives this on iOS has nothing to turn on.
    func rowEditing(_ isEditing: Bool) -> some View {
        #if os(macOS)
        self
        #else
        environment(\.editMode, .constant(isEditing ? .active : .inactive))
        #endif
    }
}

// MARK: - Text entry

extension View {

    /// A field for a server address: no capitalisation, no autocorrection, and
    /// on iOS the URL keyboard.
    func serverAddressEntry() -> some View {
        #if os(macOS)
        autocorrectionDisabled()
            .submitLabel(.next)
        #else
        textInputAutocapitalization(.never)
            .keyboardType(.URL)
            .autocorrectionDisabled()
            .textContentType(.URL)
            .submitLabel(.next)
        #endif
    }

    /// A field for a username: the same, plus the hint that lets a password
    /// manager fill it.
    func usernameEntry() -> some View {
        #if os(macOS)
        autocorrectionDisabled()
            .textContentType(.username)
            .submitLabel(.next)
        #else
        textInputAutocapitalization(.never)
            .autocorrectionDisabled()
            .textContentType(.username)
            .submitLabel(.next)
        #endif
    }
}

// MARK: - Clipboard

/// Puts text on the system clipboard — the pasteboard on iOS, the general
/// pasteboard on macOS, which clears what was there first or the new string
/// is appended to the old types rather than replacing them.
@MainActor
func copyToPasteboard(_ text: String) {
    #if os(macOS)
    NSPasteboard.general.clearContents()
    NSPasteboard.general.setString(text, forType: .string)
    #else
    UIPasteboard.general.string = text
    #endif
}
