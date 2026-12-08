#!/usr/bin/env python3
"""
Generates myTunes.xcodeproj from the files on disk.

Kept in the repo so adding a source file is `python3 scripts/generate_project.py`
rather than a hand-edit of project.pbxproj. The generated project is committed;
this script only has to be re-run when files are added or removed.
"""
import hashlib
import os
import pathlib
import sys

ROOT = pathlib.Path(__file__).resolve().parent.parent  # ios/
APP = "myTunes"
TESTS = "myTunesTests"
BUNDLE_ID = "dev.notdone.mytunes"
TEAM = "2S4A4V6TJD"
DEPLOYMENT_TARGET = "26.0"
SWIFT_VERSION = "6.0"
# The app version shown in Settings and the App Store. Keep it in step with
# android/app/build.gradle.kts, so every download in a release matches.
VERSION = "1.0.4"
BUILD = "1"

# The Mac app. A second target over the same sources rather than a Catalyst
# build of the first: everything under myTunes/ is compiled again for macOS,
# except the handful of files listed below, and the macOS/ folder supplies what
# replaces them.
MAC_TARGET = "myTunes-Mac"
MAC_DIR = "macOS"
# The same bundle ID as the iPhone app: one App Store listing, bought once
# and installed on both ("universal purchase").
MAC_BUNDLE_ID = BUNDLE_ID
MAC_DEPLOYMENT_TARGET = "26.0"

# What the Mac target does not compile, and what stands in for each.
#
#   myTunesApp.swift      -> macOS/myTunesMacApp.swift: windows and menus, and
#                            no `.backgroundTask(.urlSession:)`, which is an
#                            iOS scene modifier.
#   Views/RootView.swift  -> macOS/MacRootView.swift: a sidebar, not a TabView.
#   Views/MiniPlayerView  -> macOS/MacPlaybackBar.swift: `tabViewBottomAccessory`
#                            is a tab-bar feature, and there is no tab bar.
#   Views/NowPlayingView  -> macOS/MacNowPlayingView.swift + MacQueueView.swift:
#                            a window rather than a sheet, and no
#                            `AVRoutePickerView` (output selection is the
#                            system's job on a Mac) and no `EditButton`.
#   Player/AudioSession   -> nothing. macOS has no `AVAudioSession`; see the
#                            comment on `PlayerEngine.activateAudioSession()`.
MAC_EXCLUDED_SOURCES = {
    f"{APP}/myTunesApp.swift",
    f"{APP}/Views/RootView.swift",
    f"{APP}/Views/MiniPlayerView.swift",
    f"{APP}/Views/NowPlayingView.swift",
    f"{APP}/Player/AudioSession.swift",
}

used_ids = set()


def oid(*parts):
    """Deterministic 24-hex-char object id."""
    key = "::".join(parts)
    h = hashlib.sha256(key.encode()).hexdigest().upper()[:24]
    while h in used_ids:
        h = hashlib.sha256((key + "!").encode()).hexdigest().upper()[:24]
        key += "!"
    used_ids.add(h)
    return h


def collect():
    """Every source and resource under ios/myTunes, grouped by folder."""
    base = ROOT / APP
    sources, resources = [], []
    for path in sorted(base.rglob("*")):
        if path.is_dir():
            if path.suffix == ".xcassets":
                resources.append(path.relative_to(ROOT))
            continue
        if any(p.suffix == ".xcassets" for p in path.parents):
            continue
        if path.suffix == ".swift":
            sources.append(path.relative_to(ROOT))
        elif path.name == "Info.plist":
            pass  # referenced via INFOPLIST_FILE, never copied as a resource
        elif path.suffix in {".png", ".jpg", ".json", ".strings", ".xcstrings", ".xcprivacy"}:
            resources.append(path.relative_to(ROOT))
    return sources, resources


def collect_mac():
    """Every source and resource under ios/macOS, grouped the same way."""
    base = ROOT / MAC_DIR
    sources, resources = [], []
    if not base.is_dir():
        return sources, resources
    for path in sorted(base.rglob("*")):
        if path.is_dir():
            if path.suffix == ".xcassets":
                resources.append(path.relative_to(ROOT))
            continue
        if any(p.suffix == ".xcassets" for p in path.parents):
            continue
        if path.suffix == ".swift":
            sources.append(path.relative_to(ROOT))
        elif path.name == "Info.plist" or path.suffix == ".entitlements":
            pass  # referenced by build setting, never copied as a resource
        elif path.suffix in {".png", ".jpg", ".json", ".strings", ".xcstrings", ".xcprivacy"}:
            resources.append(path.relative_to(ROOT))
    return sources, resources


def collect_tests():
    """Every Swift file under ios/myTunesTests, if that directory exists."""
    base = ROOT / TESTS
    if not base.is_dir():
        return []
    return [p.relative_to(ROOT) for p in sorted(base.rglob("*.swift"))]


def build_group_tree(paths):
    """Nested dict of folder -> {files: [...], dirs: {...}}."""
    tree = {"files": [], "dirs": {}}
    for p in paths:
        parts = list(p.parts)
        node = tree
        for part in parts[:-1]:
            node = node["dirs"].setdefault(part, {"files": [], "dirs": {}})
        node["files"].append(p)
    return tree


FILE_TYPES = {
    ".swift": "sourcecode.swift",
    ".plist": "text.plist.xml",
    ".entitlements": "text.plist.entitlements",
    ".xcassets": "folder.assetcatalog",
    ".png": "image.png",
    ".json": "text.json",
    ".md": "net.daringfireball.markdown",
}


def main():
    sources, resources = collect()
    mac_only_sources, mac_resources = collect_mac()
    test_sources = collect_tests()
    info_plist = pathlib.Path(APP) / "Support" / "Info.plist"
    mac_info_plist = pathlib.Path(MAC_DIR) / "Support" / "Info.plist"

    # What the Mac target compiles: the shared app, minus the files that are
    # iOS-shaped, plus the Mac view layer.
    mac_shared = [p for p in sources if str(p) not in MAC_EXCLUDED_SOURCES]
    missing = MAC_EXCLUDED_SOURCES - {str(p) for p in sources}
    if missing:
        raise SystemExit(
            "MAC_EXCLUDED_SOURCES names files that are not on disk: "
            + ", ".join(sorted(missing))
        )
    mac_sources = mac_shared + mac_only_sources
    has_mac = bool(mac_only_sources)

    all_files = sources + resources + [info_plist] + test_sources
    if has_mac:
        all_files += mac_only_sources + mac_resources + [mac_info_plist]

    file_refs = {p: oid("fileRef", str(p)) for p in all_files}
    source_build_files = {p: oid("buildFile", str(p)) for p in sources}
    resource_build_files = {p: oid("buildFileRes", str(p)) for p in resources}
    test_build_files = {p: oid("buildFileTest", str(p)) for p in test_sources}
    # A file in two targets needs a build-file object per target, over the one
    # shared file reference.
    mac_build_files = {p: oid("buildFileMac", str(p)) for p in mac_sources}
    mac_resource_build_files = {p: oid("buildFileMacRes", str(p)) for p in mac_resources}

    mac_product_ref = oid("product", MAC_TARGET)
    mac_target_id = oid("target", MAC_TARGET)
    mac_sources_phase = oid("phase", "mac.sources")
    mac_resources_phase = oid("phase", "mac.resources")
    mac_frameworks_phase = oid("phase", "mac.frameworks")
    mac_config_list = oid("configlist", "mac")
    mac_debug = oid("config", "mac.debug")
    mac_release = oid("config", "mac.release")

    # Test-bundle objects, only emitted when there are tests on disk.
    test_product_ref = oid("product", TESTS)
    test_target_id = oid("target", TESTS)
    test_sources_phase = oid("phase", "tests.sources")
    test_frameworks_phase = oid("phase", "tests.frameworks")
    test_resources_phase = oid("phase", "tests.resources")
    test_config_list = oid("configlist", "tests")
    test_debug = oid("config", "tests.debug")
    test_release = oid("config", "tests.release")
    test_dependency = oid("dependency", TESTS)
    test_proxy = oid("proxy", TESTS)

    product_ref = oid("product", APP)
    main_group = oid("group", "<root>")
    products_group = oid("group", "Products")
    target_id = oid("target", APP)
    project_id = oid("project", APP)
    sources_phase = oid("phase", "sources")
    resources_phase = oid("phase", "resources")
    frameworks_phase = oid("phase", "frameworks")
    project_config_list = oid("configlist", "project")
    target_config_list = oid("configlist", "target")
    project_debug = oid("config", "project.debug")
    project_release = oid("config", "project.release")
    target_debug = oid("config", "target.debug")
    target_release = oid("config", "target.release")

    tree = build_group_tree(all_files)
    group_ids = {}

    def assign_group_ids(node, path=""):
        group_ids[path] = oid("group", path or "<app>")
        for name, child in node["dirs"].items():
            assign_group_ids(child, f"{path}/{name}" if path else name)

    assign_group_ids(tree)

    out = []
    w = out.append

    w("// !$*UTF8*$!")
    w("{")
    w("\tarchiveVersion = 1;")
    w("\tclasses = {")
    w("\t};")
    w("\tobjectVersion = 56;")
    w("\tobjects = {")

    # PBXBuildFile
    w("\n/* Begin PBXBuildFile section */")
    for p in sources:
        w(f"\t\t{source_build_files[p]} /* {p.name} in Sources */ = {{isa = PBXBuildFile; "
          f"fileRef = {file_refs[p]} /* {p.name} */; }};")
    for p in resources:
        w(f"\t\t{resource_build_files[p]} /* {p.name} in Resources */ = {{isa = PBXBuildFile; "
          f"fileRef = {file_refs[p]} /* {p.name} */; }};")
    for p in test_sources:
        w(f"\t\t{test_build_files[p]} /* {p.name} in Sources */ = {{isa = PBXBuildFile; "
          f"fileRef = {file_refs[p]} /* {p.name} */; }};")
    if has_mac:
        for p in mac_sources:
            w(f"\t\t{mac_build_files[p]} /* {p.name} in Sources */ = {{isa = PBXBuildFile; "
              f"fileRef = {file_refs[p]} /* {p.name} */; }};")
        for p in mac_resources:
            w(f"\t\t{mac_resource_build_files[p]} /* {p.name} in Resources */ = "
              f"{{isa = PBXBuildFile; fileRef = {file_refs[p]} /* {p.name} */; }};")
    w("/* End PBXBuildFile section */")

    # PBXFileReference
    w("\n/* Begin PBXFileReference section */")
    w(f"\t\t{product_ref} /* {APP}.app */ = {{isa = PBXFileReference; explicitFileType = "
      f'wrapper.application; includeInIndex = 0; path = "{APP}.app"; sourceTree = BUILT_PRODUCTS_DIR; }};')
    if has_mac:
        w(f"\t\t{mac_product_ref} /* {APP}.app (macOS) */ = {{isa = PBXFileReference; "
          f'explicitFileType = wrapper.application; includeInIndex = 0; path = "{APP}.app"; '
          "sourceTree = BUILT_PRODUCTS_DIR; };")
    if test_sources:
        w(f"\t\t{test_product_ref} /* {TESTS}.xctest */ = {{isa = PBXFileReference; explicitFileType = "
          f'wrapper.cfbundle; includeInIndex = 0; path = "{TESTS}.xctest"; '
          "sourceTree = BUILT_PRODUCTS_DIR; };")
    for p in all_files:
        ftype = FILE_TYPES.get(p.suffix, "text")
        w(f"\t\t{file_refs[p]} /* {p.name} */ = {{isa = PBXFileReference; lastKnownFileType = "
          f'{ftype}; path = "{p.name}"; sourceTree = "<group>"; }};')
    w("/* End PBXFileReference section */")

    # PBXFrameworksBuildPhase
    w("\n/* Begin PBXFrameworksBuildPhase section */")
    w(f"\t\t{frameworks_phase} /* Frameworks */ = {{")
    w("\t\t\tisa = PBXFrameworksBuildPhase;")
    w("\t\t\tbuildActionMask = 2147483647;")
    w("\t\t\tfiles = (\n\t\t\t);")
    w("\t\t\trunOnlyForDeploymentPostprocessing = 0;")
    w("\t\t};")
    if has_mac:
        w(f"\t\t{mac_frameworks_phase} /* Frameworks */ = {{")
        w("\t\t\tisa = PBXFrameworksBuildPhase;")
        w("\t\t\tbuildActionMask = 2147483647;")
        w("\t\t\tfiles = (\n\t\t\t);")
        w("\t\t\trunOnlyForDeploymentPostprocessing = 0;")
        w("\t\t};")
    if test_sources:
        w(f"\t\t{test_frameworks_phase} /* Frameworks */ = {{")
        w("\t\t\tisa = PBXFrameworksBuildPhase;")
        w("\t\t\tbuildActionMask = 2147483647;")
        w("\t\t\tfiles = (\n\t\t\t);")
        w("\t\t\trunOnlyForDeploymentPostprocessing = 0;")
        w("\t\t};")
    w("/* End PBXFrameworksBuildPhase section */")

    # PBXGroup
    w("\n/* Begin PBXGroup section */")
    w(f"\t\t{main_group} = {{")
    w("\t\t\tisa = PBXGroup;")
    w("\t\t\tchildren = (")
    w(f"\t\t\t\t{group_ids[APP]} /* {APP} */,")
    if has_mac:
        w(f"\t\t\t\t{group_ids[MAC_DIR]} /* {MAC_DIR} */,")
    if test_sources:
        w(f"\t\t\t\t{group_ids[TESTS]} /* {TESTS} */,")
    w(f"\t\t\t\t{products_group} /* Products */,")
    w("\t\t\t);")
    w("\t\t\tsourceTree = \"<group>\";")
    w("\t\t};")
    w(f"\t\t{products_group} /* Products */ = {{")
    w("\t\t\tisa = PBXGroup;")
    w("\t\t\tchildren = (")
    w(f"\t\t\t\t{product_ref} /* {APP}.app */,")
    if has_mac:
        w(f"\t\t\t\t{mac_product_ref} /* {APP}.app (macOS) */,")
    if test_sources:
        w(f"\t\t\t\t{test_product_ref} /* {TESTS}.xctest */,")
    w("\t\t\t);")
    w("\t\t\tname = Products;")
    w("\t\t\tsourceTree = \"<group>\";")
    w("\t\t};")

    def emit_group(node, path, name):
        gid = group_ids[path]
        w(f"\t\t{gid} /* {name} */ = {{")
        w("\t\t\tisa = PBXGroup;")
        w("\t\t\tchildren = (")
        for child_name in sorted(node["dirs"]):
            child_path = f"{path}/{child_name}" if path else child_name
            w(f"\t\t\t\t{group_ids[child_path]} /* {child_name} */,")
        for f in sorted(node["files"], key=lambda p: p.name):
            w(f"\t\t\t\t{file_refs[f]} /* {f.name} */,")
        w("\t\t\t);")
        if path:
            w(f'\t\t\tpath = "{name}";')
        w("\t\t\tsourceTree = \"<group>\";")
        w("\t\t};")
        for child_name, child in node["dirs"].items():
            child_path = f"{path}/{child_name}" if path else child_name
            emit_group(child, child_path, child_name)

    # The root of the tree is ios/ itself; its only child is the myTunes group.
    for child_name, child in tree["dirs"].items():
        emit_group(child, child_name, child_name)
    w("/* End PBXGroup section */")

    # PBXNativeTarget
    w("\n/* Begin PBXNativeTarget section */")
    w(f"\t\t{target_id} /* {APP} */ = {{")
    w("\t\t\tisa = PBXNativeTarget;")
    w(f"\t\t\tbuildConfigurationList = {target_config_list};")
    w("\t\t\tbuildPhases = (")
    w(f"\t\t\t\t{sources_phase} /* Sources */,")
    w(f"\t\t\t\t{frameworks_phase} /* Frameworks */,")
    w(f"\t\t\t\t{resources_phase} /* Resources */,")
    w("\t\t\t);")
    w("\t\t\tbuildRules = (\n\t\t\t);")
    w("\t\t\tdependencies = (\n\t\t\t);")
    w(f'\t\t\tname = "{APP}";')
    w(f'\t\t\tproductName = "{APP}";')
    w(f"\t\t\tproductReference = {product_ref} /* {APP}.app */;")
    w("\t\t\tproductType = \"com.apple.product-type.application\";")
    w("\t\t};")
    if has_mac:
        w(f"\t\t{mac_target_id} /* {MAC_TARGET} */ = {{")
        w("\t\t\tisa = PBXNativeTarget;")
        w(f"\t\t\tbuildConfigurationList = {mac_config_list};")
        w("\t\t\tbuildPhases = (")
        w(f"\t\t\t\t{mac_sources_phase} /* Sources */,")
        w(f"\t\t\t\t{mac_frameworks_phase} /* Frameworks */,")
        w(f"\t\t\t\t{mac_resources_phase} /* Resources */,")
        w("\t\t\t);")
        w("\t\t\tbuildRules = (\n\t\t\t);")
        w("\t\t\tdependencies = (\n\t\t\t);")
        w(f'\t\t\tname = "{MAC_TARGET}";')
        w(f'\t\t\tproductName = "{APP}";')
        w(f"\t\t\tproductReference = {mac_product_ref} /* {APP}.app (macOS) */;")
        w("\t\t\tproductType = \"com.apple.product-type.application\";")
        w("\t\t};")
    if test_sources:
        w(f"\t\t{test_target_id} /* {TESTS} */ = {{")
        w("\t\t\tisa = PBXNativeTarget;")
        w(f"\t\t\tbuildConfigurationList = {test_config_list};")
        w("\t\t\tbuildPhases = (")
        w(f"\t\t\t\t{test_sources_phase} /* Sources */,")
        w(f"\t\t\t\t{test_frameworks_phase} /* Frameworks */,")
        w(f"\t\t\t\t{test_resources_phase} /* Resources */,")
        w("\t\t\t);")
        w("\t\t\tbuildRules = (\n\t\t\t);")
        w("\t\t\tdependencies = (")
        w(f"\t\t\t\t{test_dependency} /* PBXTargetDependency */,")
        w("\t\t\t);")
        w(f'\t\t\tname = "{TESTS}";')
        w(f'\t\t\tproductName = "{TESTS}";')
        w(f"\t\t\tproductReference = {test_product_ref} /* {TESTS}.xctest */;")
        w("\t\t\tproductType = \"com.apple.product-type.bundle.unit-test\";")
        w("\t\t};")
    w("/* End PBXNativeTarget section */")

    if test_sources:
        w("\n/* Begin PBXTargetDependency section */")
        w(f"\t\t{test_dependency} /* PBXTargetDependency */ = {{")
        w("\t\t\tisa = PBXTargetDependency;")
        w(f"\t\t\ttarget = {target_id} /* {APP} */;")
        w(f"\t\t\ttargetProxy = {test_proxy} /* PBXContainerItemProxy */;")
        w("\t\t};")
        w("/* End PBXTargetDependency section */")

        w("\n/* Begin PBXContainerItemProxy section */")
        w(f"\t\t{test_proxy} /* PBXContainerItemProxy */ = {{")
        w("\t\t\tisa = PBXContainerItemProxy;")
        w(f"\t\t\tcontainerPortal = {project_id} /* Project object */;")
        w("\t\t\tproxyType = 1;")
        w(f"\t\t\tremoteGlobalIDString = {target_id};")
        w(f'\t\t\tremoteInfo = "{APP}";')
        w("\t\t};")
        w("/* End PBXContainerItemProxy section */")

    # PBXProject
    w("\n/* Begin PBXProject section */")
    w(f"\t\t{project_id} /* Project object */ = {{")
    w("\t\t\tisa = PBXProject;")
    w("\t\t\tattributes = {")
    w("\t\t\t\tBuildIndependentTargetsInParallel = 1;")
    w("\t\t\t\tLastSwiftUpdateCheck = 2720;")
    w("\t\t\t\tLastUpgradeCheck = 2720;")
    w("\t\t\t\tTargetAttributes = {")
    w(f"\t\t\t\t\t{target_id} = {{")
    w("\t\t\t\t\t\tCreatedOnToolsVersion = 27.2;")
    w("\t\t\t\t\t};")
    if has_mac:
        w(f"\t\t\t\t\t{mac_target_id} = {{")
        w("\t\t\t\t\t\tCreatedOnToolsVersion = 27.2;")
        w("\t\t\t\t\t};")
    w("\t\t\t\t};")
    w("\t\t\t};")
    w(f"\t\t\tbuildConfigurationList = {project_config_list};")
    w("\t\t\tcompatibilityVersion = \"Xcode 14.0\";")
    w("\t\t\tdevelopmentRegion = en;")
    w("\t\t\thasScannedForEncodings = 0;")
    w("\t\t\tknownRegions = (\n\t\t\t\ten,\n\t\t\t\tBase,\n\t\t\t);")
    w(f"\t\t\tmainGroup = {main_group};")
    w("\t\t\tminimizedProjectReferenceProxies = 1;")
    w(f"\t\t\tproductRefGroup = {products_group} /* Products */;")
    w("\t\t\tprojectDirPath = \"\";")
    w("\t\t\tprojectRoot = \"\";")
    w("\t\t\ttargets = (")
    w(f"\t\t\t\t{target_id} /* {APP} */,")
    if has_mac:
        w(f"\t\t\t\t{mac_target_id} /* {MAC_TARGET} */,")
    if test_sources:
        w(f"\t\t\t\t{test_target_id} /* {TESTS} */,")
    w("\t\t\t);")
    w("\t\t};")
    w("/* End PBXProject section */")

    # PBXResourcesBuildPhase
    w("\n/* Begin PBXResourcesBuildPhase section */")
    w(f"\t\t{resources_phase} /* Resources */ = {{")
    w("\t\t\tisa = PBXResourcesBuildPhase;")
    w("\t\t\tbuildActionMask = 2147483647;")
    w("\t\t\tfiles = (")
    for p in resources:
        w(f"\t\t\t\t{resource_build_files[p]} /* {p.name} in Resources */,")
    w("\t\t\t);")
    w("\t\t\trunOnlyForDeploymentPostprocessing = 0;")
    w("\t\t};")
    if has_mac:
        w(f"\t\t{mac_resources_phase} /* Resources */ = {{")
        w("\t\t\tisa = PBXResourcesBuildPhase;")
        w("\t\t\tbuildActionMask = 2147483647;")
        w("\t\t\tfiles = (")
        for p in mac_resources:
            w(f"\t\t\t\t{mac_resource_build_files[p]} /* {p.name} in Resources */,")
        w("\t\t\t);")
        w("\t\t\trunOnlyForDeploymentPostprocessing = 0;")
        w("\t\t};")
    if test_sources:
        w(f"\t\t{test_resources_phase} /* Resources */ = {{")
        w("\t\t\tisa = PBXResourcesBuildPhase;")
        w("\t\t\tbuildActionMask = 2147483647;")
        w("\t\t\tfiles = (\n\t\t\t);")
        w("\t\t\trunOnlyForDeploymentPostprocessing = 0;")
        w("\t\t};")
    w("/* End PBXResourcesBuildPhase section */")

    # PBXSourcesBuildPhase
    w("\n/* Begin PBXSourcesBuildPhase section */")
    w(f"\t\t{sources_phase} /* Sources */ = {{")
    w("\t\t\tisa = PBXSourcesBuildPhase;")
    w("\t\t\tbuildActionMask = 2147483647;")
    w("\t\t\tfiles = (")
    for p in sources:
        w(f"\t\t\t\t{source_build_files[p]} /* {p.name} in Sources */,")
    w("\t\t\t);")
    w("\t\t\trunOnlyForDeploymentPostprocessing = 0;")
    w("\t\t};")
    if has_mac:
        w(f"\t\t{mac_sources_phase} /* Sources */ = {{")
        w("\t\t\tisa = PBXSourcesBuildPhase;")
        w("\t\t\tbuildActionMask = 2147483647;")
        w("\t\t\tfiles = (")
        for p in mac_sources:
            w(f"\t\t\t\t{mac_build_files[p]} /* {p.name} in Sources */,")
        w("\t\t\t);")
        w("\t\t\trunOnlyForDeploymentPostprocessing = 0;")
        w("\t\t};")
    if test_sources:
        w(f"\t\t{test_sources_phase} /* Sources */ = {{")
        w("\t\t\tisa = PBXSourcesBuildPhase;")
        w("\t\t\tbuildActionMask = 2147483647;")
        w("\t\t\tfiles = (")
        for p in test_sources:
            w(f"\t\t\t\t{test_build_files[p]} /* {p.name} in Sources */,")
        w("\t\t\t);")
        w("\t\t\trunOnlyForDeploymentPostprocessing = 0;")
        w("\t\t};")
    w("/* End PBXSourcesBuildPhase section */")

    # XCBuildConfiguration
    shared_project = {
        "ALWAYS_SEARCH_USER_PATHS": "NO",
        "ASSETCATALOG_COMPILER_GENERATE_SWIFT_ASSET_SYMBOL_EXTENSIONS": "YES",
        "CLANG_ANALYZER_NONNULL": "YES",
        "CLANG_ANALYZER_NUMBER_OBJECT_CONVERSION": "YES_AGGRESSIVE",
        "CLANG_ENABLE_MODULES": "YES",
        "CLANG_ENABLE_OBJC_ARC": "YES",
        "CLANG_ENABLE_OBJC_WEAK": "YES",
        "CLANG_WARN_BLOCK_CAPTURE_AUTORELEASING": "YES",
        "CLANG_WARN_BOOL_CONVERSION": "YES",
        "CLANG_WARN_COMMA": "YES",
        "CLANG_WARN_CONSTANT_CONVERSION": "YES",
        "CLANG_WARN_DEPRECATED_OBJC_IMPLEMENTATIONS": "YES",
        "CLANG_WARN_DIRECT_OBJC_ISA_USAGE": "YES_ERROR",
        "CLANG_WARN_DOCUMENTATION_COMMENTS": "YES",
        "CLANG_WARN_EMPTY_BODY": "YES",
        "CLANG_WARN_ENUM_CONVERSION": "YES",
        "CLANG_WARN_INFINITE_RECURSION": "YES",
        "CLANG_WARN_INT_CONVERSION": "YES",
        "CLANG_WARN_NON_LITERAL_NULL_CONVERSION": "YES",
        "CLANG_WARN_OBJC_LITERAL_CONVERSION": "YES",
        "CLANG_WARN_OBJC_ROOT_CLASS": "YES_ERROR",
        "CLANG_WARN_QUOTED_INCLUDE_IN_FRAMEWORK_HEADER": "YES",
        "CLANG_WARN_RANGE_LOOP_ANALYSIS": "YES",
        "CLANG_WARN_STRICT_PROTOTYPES": "YES",
        "CLANG_WARN_SUSPICIOUS_MOVE": "YES",
        "CLANG_WARN_UNGUARDED_AVAILABILITY": "YES_AGGRESSIVE",
        "CLANG_WARN_UNREACHABLE_CODE": "YES",
        "CLANG_WARN__DUPLICATE_METHOD_MATCH": "YES",
        "COPY_PHASE_STRIP": "NO",
        "ENABLE_STRICT_OBJC_MSGSEND": "YES",
        "ENABLE_USER_SCRIPT_SANDBOXING": "YES",
        "GCC_C_LANGUAGE_STANDARD": "gnu17",
        "GCC_NO_COMMON_BLOCKS": "YES",
        "GCC_WARN_64_TO_32_BIT_CONVERSION": "YES",
        "GCC_WARN_ABOUT_RETURN_TYPE": "YES_ERROR",
        "GCC_WARN_UNDECLARED_SELECTOR": "YES",
        "GCC_WARN_UNINITIALIZED_AUTOS": "YES_AGGRESSIVE",
        "GCC_WARN_UNUSED_FUNCTION": "YES",
        "GCC_WARN_UNUSED_VARIABLE": "YES",
        "IPHONEOS_DEPLOYMENT_TARGET": DEPLOYMENT_TARGET,
        "LOCALIZATION_PREFERS_STRING_CATALOGS": "YES",
        "MTL_FAST_MATH": "YES",
        "SDKROOT": "iphoneos",
        "SWIFT_EMIT_LOC_STRINGS": "YES",
        "SWIFT_VERSION": SWIFT_VERSION,
    }
    project_debug_only = {
        "DEBUG_INFORMATION_FORMAT": "dwarf",
        "ENABLE_TESTABILITY": "YES",
        "GCC_DYNAMIC_NO_PIC": "NO",
        "GCC_OPTIMIZATION_LEVEL": "0",
        "GCC_PREPROCESSOR_DEFINITIONS": '("DEBUG=1", "$(inherited)")',
        "MTL_ENABLE_DEBUG_INFO": "INCLUDE_SOURCE",
        "ONLY_ACTIVE_ARCH": "YES",
        "SWIFT_ACTIVE_COMPILATION_CONDITIONS": '"DEBUG $(inherited)"',
        "SWIFT_OPTIMIZATION_LEVEL": '"-Onone"',
    }
    project_release_only = {
        "DEBUG_INFORMATION_FORMAT": '"dwarf-with-dsym"',
        "ENABLE_NS_ASSERTIONS": "NO",
        "MTL_ENABLE_DEBUG_INFO": "NO",
        "SWIFT_COMPILATION_MODE": "wholemodule",
        "VALIDATE_PRODUCT": "YES",
    }
    shared_target = {
        "ASSETCATALOG_COMPILER_APPICON_NAME": "AppIcon",
        "ASSETCATALOG_COMPILER_GLOBAL_ACCENT_COLOR_NAME": "AccentColor",
        "CODE_SIGN_STYLE": "Automatic",
        "CURRENT_PROJECT_VERSION": BUILD,
        "DEVELOPMENT_ASSET_PATHS": '""',
        "DEVELOPMENT_TEAM": TEAM,
        "ENABLE_PREVIEWS": "YES",
        "GENERATE_INFOPLIST_FILE": "NO",
        "INFOPLIST_FILE": f'"{APP}/Support/Info.plist"',
        "LD_RUNPATH_SEARCH_PATHS": '("$(inherited)", "@executable_path/Frameworks")',
        "MARKETING_VERSION": VERSION,
        "PRODUCT_BUNDLE_IDENTIFIER": BUNDLE_ID,
        "PRODUCT_NAME": '"$(TARGET_NAME)"',
        "SWIFT_EMIT_LOC_STRINGS": "YES",
        "SWIFT_VERSION": SWIFT_VERSION,
        # iPhone only. iPads run it as an iPhone app; an iPad layout of its own
        # is not something this app has, so it does not claim one.
        "TARGETED_DEVICE_FAMILY": '"1"',
    }

    def emit_config(ident, name, settings):
        w(f"\t\t{ident} /* {name} */ = {{")
        w("\t\t\tisa = XCBuildConfiguration;")
        w("\t\t\tbuildSettings = {")
        for key in sorted(settings):
            w(f"\t\t\t\t{key} = {settings[key]};")
        w("\t\t\t};")
        w(f"\t\t\tname = {name};")
        w("\t\t};")

    # The unit-test bundle is hosted by the app, so `@testable import myTunes`
    # sees the app's internal API. ENABLE_TESTABILITY is already YES for Debug
    # at the project level.
    shared_test_target = {
        "BUNDLE_LOADER": '"$(TEST_HOST)"',
        "CODE_SIGN_STYLE": "Automatic",
        "CURRENT_PROJECT_VERSION": BUILD,
        "DEVELOPMENT_TEAM": TEAM,
        "GENERATE_INFOPLIST_FILE": "YES",
        "IPHONEOS_DEPLOYMENT_TARGET": DEPLOYMENT_TARGET,
        "LD_RUNPATH_SEARCH_PATHS": (
            '("$(inherited)", "@executable_path/Frameworks", "@loader_path/Frameworks")'
        ),
        "MARKETING_VERSION": VERSION,
        "PRODUCT_BUNDLE_IDENTIFIER": f"{BUNDLE_ID}.tests",
        "PRODUCT_NAME": '"$(TARGET_NAME)"',
        "SWIFT_EMIT_LOC_STRINGS": "NO",
        "SWIFT_VERSION": SWIFT_VERSION,
        "TARGETED_DEVICE_FAMILY": '"1"',
        "TEST_HOST": f'"$(BUILT_PRODUCTS_DIR)/{APP}.app/{APP}"',
    }

    # The Mac app. Everything the iOS target gets from the project level that
    # names a phone — the SDK, the deployment target, the device family — is
    # overridden here, and nothing else differs: same Swift version, same
    # warnings, same team.
    shared_mac_target = {
        "ASSETCATALOG_COMPILER_APPICON_NAME": "AppIcon",
        "ASSETCATALOG_COMPILER_GLOBAL_ACCENT_COLOR_NAME": "AccentColor",
        # The App Sandbox, which the Mac App Store requires, with outgoing
        # network access and nothing else. Neither entitlement is restricted,
        # so a clone of this repository still builds and runs without a
        # provisioning profile. The hardened runtime is what notarization of
        # the downloadable .dmg requires; the App Store build carries it too.
        "CODE_SIGN_ENTITLEMENTS": f'"{MAC_DIR}/Support/myTunes.entitlements"',
        "ENABLE_HARDENED_RUNTIME": "YES",
        "CODE_SIGN_STYLE": "Automatic",
        "COMBINE_HIDPI_IMAGES": "YES",
        "CURRENT_PROJECT_VERSION": BUILD,
        "DEVELOPMENT_ASSET_PATHS": '""',
        "DEVELOPMENT_TEAM": TEAM,
        "ENABLE_PREVIEWS": "YES",
        "GENERATE_INFOPLIST_FILE": "NO",
        "INFOPLIST_FILE": f'"{MAC_DIR}/Support/Info.plist"',
        "LD_RUNPATH_SEARCH_PATHS": '("$(inherited)", "@executable_path/../Frameworks")',
        "MACOSX_DEPLOYMENT_TARGET": MAC_DEPLOYMENT_TARGET,
        "MARKETING_VERSION": VERSION,
        "PRODUCT_BUNDLE_IDENTIFIER": MAC_BUNDLE_ID,
        # The target is myTunes-Mac so the two are told apart in Xcode and on
        # the xcodebuild command line; the app the user sees is myTunes.
        "PRODUCT_NAME": f'"{APP}"',
        "SDKROOT": "macosx",
        "SUPPORTED_PLATFORMS": '"macosx"',
        "SUPPORTS_MACCATALYST": "NO",
        "SWIFT_EMIT_LOC_STRINGS": "YES",
        "SWIFT_VERSION": SWIFT_VERSION,
    }

    w("\n/* Begin XCBuildConfiguration section */")
    emit_config(project_debug, "Debug", {**shared_project, **project_debug_only})
    emit_config(project_release, "Release", {**shared_project, **project_release_only})
    emit_config(target_debug, "Debug", shared_target)
    emit_config(target_release, "Release", shared_target)
    if has_mac:
        emit_config(mac_debug, "Debug", shared_mac_target)
        emit_config(mac_release, "Release", shared_mac_target)
    if test_sources:
        emit_config(test_debug, "Debug", shared_test_target)
        emit_config(test_release, "Release", shared_test_target)
    w("/* End XCBuildConfiguration section */")

    config_lists = [
        (project_config_list, f'PBXProject "{APP}"', project_debug, project_release),
        (target_config_list, f'PBXNativeTarget "{APP}"', target_debug, target_release),
    ]
    if has_mac:
        config_lists.append(
            (mac_config_list, f'PBXNativeTarget "{MAC_TARGET}"', mac_debug, mac_release)
        )
    if test_sources:
        config_lists.append(
            (test_config_list, f'PBXNativeTarget "{TESTS}"', test_debug, test_release)
        )

    w("\n/* Begin XCConfigurationList section */")
    for ident, label, debug, release in config_lists:
        w(f"\t\t{ident} /* Build configuration list for {label} */ = {{")
        w("\t\t\tisa = XCConfigurationList;")
        w("\t\t\tbuildConfigurations = (")
        w(f"\t\t\t\t{debug} /* Debug */,")
        w(f"\t\t\t\t{release} /* Release */,")
        w("\t\t\t);")
        w("\t\t\tdefaultConfigurationIsVisible = 0;")
        w("\t\t\tdefaultConfigurationName = Release;")
        w("\t\t};")
    w("/* End XCConfigurationList section */")

    w("\t};")
    w(f"\trootObject = {project_id} /* Project object */;")
    w("}")

    proj_dir = ROOT / f"{APP}.xcodeproj"
    proj_dir.mkdir(exist_ok=True)
    (proj_dir / "project.pbxproj").write_text("\n".join(out) + "\n")

    # Shared scheme, so `xcodebuild -scheme myTunes` works on a clean checkout.
    schemes = proj_dir / "xcshareddata" / "xcschemes"
    schemes.mkdir(parents=True, exist_ok=True)
    testables = ""
    if test_sources:
        testables = TESTABLE.format(
            tests=TESTS, test_target_id=test_target_id, project_name=f"{APP}.xcodeproj"
        )
    (schemes / f"{APP}.xcscheme").write_text(SCHEME.format(
        app=APP, target_id=target_id, project_name=f"{APP}.xcodeproj", testables=testables
    ))
    if has_mac:
        # `xcodebuild -scheme myTunes-Mac -destination 'platform=macOS' build`.
        # The product inside it is myTunes.app; the scheme is named for the
        # target so the two schemes are distinguishable.
        (schemes / f"{MAC_TARGET}.xcscheme").write_text(SCHEME.format(
            app=APP,
            target_id=mac_target_id,
            project_name=f"{APP}.xcodeproj",
            testables="",
        ).replace(
            f'BlueprintName = "{APP}"', f'BlueprintName = "{MAC_TARGET}"'
        ))

    # Workspace file so Xcode opens the project cleanly.
    ws = proj_dir / "project.xcworkspace"
    ws.mkdir(exist_ok=True)
    (ws / "contents.xcworkspacedata").write_text(
        '<?xml version="1.0" encoding="UTF-8"?>\n'
        '<Workspace version = "1.0">\n'
        '   <FileRef location = "self:">\n'
        '   </FileRef>\n'
        '</Workspace>\n'
    )

    print(f"Wrote {proj_dir}/project.pbxproj")
    print(f"  {APP}: {len(sources)} source files, {len(resources)} resources")
    if has_mac:
        print(f"  {MAC_TARGET}: {len(mac_shared)} shared + {len(mac_only_sources)} Mac "
              f"source files, {len(mac_resources)} resources")
    print(f"  {TESTS}: {len(test_sources)} test files")


SCHEME = '''<?xml version="1.0" encoding="UTF-8"?>
<Scheme
   LastUpgradeVersion = "2720"
   version = "1.7">
   <BuildAction
      parallelizeBuildables = "YES"
      buildImplicitDependencies = "YES">
      <BuildActionEntries>
         <BuildActionEntry
            buildForTesting = "YES"
            buildForRunning = "YES"
            buildForProfiling = "YES"
            buildForArchiving = "YES"
            buildForAnalyzing = "YES">
            <BuildableReference
               BuildableIdentifier = "primary"
               BlueprintIdentifier = "{target_id}"
               BuildableName = "{app}.app"
               BlueprintName = "{app}"
               ReferencedContainer = "container:{project_name}">
            </BuildableReference>
         </BuildActionEntry>
      </BuildActionEntries>
   </BuildAction>
   <TestAction
      buildConfiguration = "Debug"
      selectedDebuggerIdentifier = "Xcode.DebuggerFoundation.Debugger.LLDB"
      selectedLauncherIdentifier = "Xcode.DebuggerFoundation.Launcher.LLDB"
      shouldUseLaunchSchemeArgsEnv = "YES">
      <Testables>{testables}
      </Testables>
   </TestAction>
   <LaunchAction
      buildConfiguration = "Debug"
      selectedDebuggerIdentifier = "Xcode.DebuggerFoundation.Debugger.LLDB"
      selectedLauncherIdentifier = "Xcode.DebuggerFoundation.Launcher.LLDB"
      launchStyle = "0"
      useCustomWorkingDirectory = "NO"
      ignoresPersistentStateOnLaunch = "NO"
      debugDocumentVersioning = "YES"
      debugServiceExtension = "internal"
      allowLocationSimulation = "YES">
      <BuildableProductRunnable
         runnableDebuggingMode = "0">
         <BuildableReference
            BuildableIdentifier = "primary"
            BlueprintIdentifier = "{target_id}"
            BuildableName = "{app}.app"
            BlueprintName = "{app}"
            ReferencedContainer = "container:{project_name}">
         </BuildableReference>
      </BuildableProductRunnable>
   </LaunchAction>
   <ProfileAction
      buildConfiguration = "Release"
      shouldUseLaunchSchemeArgsEnv = "YES"
      savedToolIdentifier = ""
      useCustomWorkingDirectory = "NO"
      debugDocumentVersioning = "YES">
      <BuildableProductRunnable
         runnableDebuggingMode = "0">
         <BuildableReference
            BuildableIdentifier = "primary"
            BlueprintIdentifier = "{target_id}"
            BuildableName = "{app}.app"
            BlueprintName = "{app}"
            ReferencedContainer = "container:{project_name}">
         </BuildableReference>
      </BuildableProductRunnable>
   </ProfileAction>
   <AnalyzeAction
      buildConfiguration = "Debug">
   </AnalyzeAction>
   <ArchiveAction
      buildConfiguration = "Release"
      revealArchiveInOrganizer = "YES">
   </ArchiveAction>
</Scheme>
'''

TESTABLE = '''
         <TestableReference
            skipped = "NO">
            <BuildableReference
               BuildableIdentifier = "primary"
               BlueprintIdentifier = "{test_target_id}"
               BuildableName = "{tests}.xctest"
               BlueprintName = "{tests}"
               ReferencedContainer = "container:{project_name}">
            </BuildableReference>
         </TestableReference>'''

if __name__ == "__main__":
    sys.exit(main())
