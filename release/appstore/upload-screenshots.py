#!/usr/bin/env python3
"""Replace the screenshots in one App Store screenshot set.

    python3 release/appstore/upload-screenshots.py <version-localization-id> <display-type> file.png...

Display types: APP_IPHONE_67 (6.9"/6.7" iPhone), APP_DESKTOP (Mac). Uses
release/asc for authentication.
"""
import hashlib, json, os, subprocess, sys, urllib.request

ASC = os.path.join(os.path.dirname(__file__), "..", "asc")

def asc(method, path, body=None):
    args = [ASC, method, path] + ([json.dumps(body)] if body is not None else [])
    r = subprocess.run(args, capture_output=True, text=True)
    d = json.loads(r.stdout) if r.stdout.strip() else {}
    if "errors" in d:
        raise SystemExit(f"{method} {path}: " + "; ".join(e.get("detail", "") for e in d["errors"]))
    return d

loc, kind, files = sys.argv[1], sys.argv[2], sys.argv[3:]
sets = asc("GET", f"/v1/appStoreVersionLocalizations/{loc}/appScreenshotSets")["data"]
target = next((s for s in sets if s["attributes"]["screenshotDisplayType"] == kind), None)
if target is None:
    target = asc("POST", "/v1/appScreenshotSets", {"data": {
        "type": "appScreenshotSets", "attributes": {"screenshotDisplayType": kind},
        "relationships": {"appStoreVersionLocalization": {"data": {"type": "appStoreVersionLocalizations", "id": loc}}}}})["data"]
else:
    for old in asc("GET", f"/v1/appScreenshotSets/{target['id']}/appScreenshots")["data"]:
        asc("DELETE", f"/v1/appScreenshots/{old['id']}")

for path in files:
    data = open(path, "rb").read()
    shot = asc("POST", "/v1/appScreenshots", {"data": {
        "type": "appScreenshots",
        "attributes": {"fileName": os.path.basename(path), "fileSize": len(data)},
        "relationships": {"appScreenshotSet": {"data": {"type": "appScreenshotSets", "id": target["id"]}}}}})["data"]
    for op in shot["attributes"]["uploadOperations"]:
        chunk = data[op["offset"]:op["offset"] + op["length"]]
        req = urllib.request.Request(op["url"], data=chunk, method=op["method"])
        for h in op.get("requestHeaders", []):
            req.add_header(h["name"], h["value"])
        urllib.request.urlopen(req).read()
    asc("PATCH", f"/v1/appScreenshots/{shot['id']}", {"data": {
        "type": "appScreenshots", "id": shot["id"],
        "attributes": {"uploaded": True, "sourceFileChecksum": hashlib.md5(data).hexdigest()}}})
    print("uploaded", path)
