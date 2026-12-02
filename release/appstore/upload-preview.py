#!/usr/bin/env python3
"""Replace the App Preview video in one App Store preview set.

    python3 release/appstore/upload-preview.py <version-localization-id> <preview-type> video.mp4 [poster-timecode]

Preview types: IPHONE_67 (6.9"/6.7" iPhone), DESKTOP (Mac). The poster
timecode picks the still shown before the video plays, as HH:MM:SS:FF
(frames at 30 fps), e.g. 00:00:11:00. Uses release/asc for authentication.
"""
import hashlib, json, os, subprocess, sys, time, urllib.request

ASC = os.path.join(os.path.dirname(__file__), "..", "asc")

def asc(method, path, body=None):
    args = [ASC, method, path] + ([json.dumps(body)] if body is not None else [])
    r = subprocess.run(args, capture_output=True, text=True)
    d = json.loads(r.stdout) if r.stdout.strip() else {}
    if "errors" in d:
        raise SystemExit(f"{method} {path}: " + "; ".join(e.get("detail", "") for e in d["errors"]))
    return d

loc, kind, path = sys.argv[1], sys.argv[2], sys.argv[3]
poster = sys.argv[4] if len(sys.argv) > 4 else None

sets = asc("GET", f"/v1/appStoreVersionLocalizations/{loc}/appPreviewSets")["data"]
target = next((s for s in sets if s["attributes"]["previewType"] == kind), None)
if target is None:
    target = asc("POST", "/v1/appPreviewSets", {"data": {
        "type": "appPreviewSets", "attributes": {"previewType": kind},
        "relationships": {"appStoreVersionLocalization": {"data": {"type": "appStoreVersionLocalizations", "id": loc}}}}})["data"]
else:
    for old in asc("GET", f"/v1/appPreviewSets/{target['id']}/appPreviews")["data"]:
        asc("DELETE", f"/v1/appPreviews/{old['id']}")

data = open(path, "rb").read()
attrs = {"fileName": os.path.basename(path), "fileSize": len(data), "mimeType": "video/mp4"}
if poster:
    attrs["previewFrameTimeCode"] = poster
preview = asc("POST", "/v1/appPreviews", {"data": {
    "type": "appPreviews", "attributes": attrs,
    "relationships": {"appPreviewSet": {"data": {"type": "appPreviewSets", "id": target["id"]}}}}})["data"]
for op in preview["attributes"]["uploadOperations"]:
    chunk = data[op["offset"]:op["offset"] + op["length"]]
    req = urllib.request.Request(op["url"], data=chunk, method=op["method"])
    for h in op.get("requestHeaders", []):
        req.add_header(h["name"], h["value"])
    urllib.request.urlopen(req).read()
asc("PATCH", f"/v1/appPreviews/{preview['id']}", {"data": {
    "type": "appPreviews", "id": preview["id"],
    "attributes": {"uploaded": True, "sourceFileChecksum": hashlib.md5(data).hexdigest()}}})
print("uploaded", path)

# Apple transcodes the video after upload; wait for its verdict so a rejected
# file is reported here rather than discovered at submission.
for _ in range(60):
    state = asc("GET", f"/v1/appPreviews/{preview['id']}")["data"]["attributes"]["assetDeliveryState"]
    if state["state"] in ("COMPLETE", "FAILED"):
        break
    time.sleep(10)
print("state:", state["state"], "; ".join(e.get("description", "") for e in state.get("errors") or []))
sys.exit(0 if state["state"] == "COMPLETE" else 1)
