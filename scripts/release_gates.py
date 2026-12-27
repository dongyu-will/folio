#!/usr/bin/env python3
"""Release signing, artifact verification, and publish isolation gates for CI."""

from __future__ import annotations

import argparse
import glob
import hashlib
import json
import os
import re
import shutil
import subprocess
import sys
from typing import Iterable
from urllib.parse import unquote, urlparse

SHA256_PLAIN_RE = re.compile(r"^[0-9a-fA-F]{64}$")
SHA256_COLON_RE = re.compile(r"^([0-9a-fA-F]{2}:){31}[0-9a-fA-F]{2}$")
SIGNER_PREFIX_RE = r"(?:Signer #\d+|V\d+(?:\.\d+)? Signer(?:\s*#\d+)?:)"
SIGNER_DN_RE = re.compile(
    rf"^({SIGNER_PREFIX_RE})\s+certificate DN:\s*(.*)$", re.IGNORECASE
)
SIGNER_SHA256_RE = re.compile(
    rf"^({SIGNER_PREFIX_RE})\s+certificate SHA-256 digest:\s*(.*)$", re.IGNORECASE
)
ANDROID_DEBUG_DN_RE = re.compile(r"CN\s*=\s*Android Debug", re.IGNORECASE)


def fail(message: str) -> None:
    print(f"::error::{message}", file=sys.stderr)
    sys.exit(1)


def notice(message: str) -> None:
    print(f"::notice::{message}")


def write_github_output(pairs: dict[str, str]) -> None:
    output_path = os.environ.get("GITHUB_OUTPUT", "").strip()
    if not output_path:
        return
    with open(output_path, "a", encoding="utf-8") as fh:
        for key, value in pairs.items():
            fh.write(f"{key}={value}\n")


def env_bool(name: str) -> bool:
    return os.environ.get(name, "").strip().lower() == "true"


def normalize_sha256_digest(raw: str, label: str = "ANDROID_RELEASE_CERT_SHA256") -> str:
    value = raw.strip()
    if not value:
        fail(f"Missing required {label} (expected 64-char SHA-256 hex digest).")
    if SHA256_PLAIN_RE.match(value):
        return value.lower()
    if SHA256_COLON_RE.match(value):
        return value.replace(":", "").lower()
    fail(
        f"Malformed {label}: expected 64 hex characters (optionally colon-separated)."
    )
    raise AssertionError("unreachable")


def cmd_check_macos_signing(_: argparse.Namespace) -> None:
    manual_draft = env_bool("MANUAL_DRAFT")
    key = os.environ.get("MYGO_UPDATER_PRIVATE_KEY", "").strip()
    if key:
        mode = "signed"
    elif manual_draft:
        mode = "rehearsal"
        notice(
            "MYGO_UPDATER_PRIVATE_KEY is unset on a manual draft run; "
            "running macOS packaging in unsigned rehearsal mode (isolated from releases and update feeds)."
        )
    else:
        fail(
            "MYGO_UPDATER_PRIVATE_KEY secret is required for signed macOS release builds."
        )
        return

    write_github_output({"mode": mode, "signed": "true" if mode == "signed" else "false"})
    print(f"macOS signing mode: {mode}")


def validate_https_url(raw: object, label: str, tag: str = "") -> tuple[str, str]:
    if not isinstance(raw, str) or not raw.strip():
        fail(f"{label} must be a non-empty HTTPS URL")
    url_str = raw.strip()
    parsed = urlparse(url_str)
    if parsed.scheme.lower() != "https" or not parsed.netloc:
        fail(f"{label} must use https:// with a valid host: {url_str!r}")
    basename = unquote(os.path.basename(parsed.path))
    if not basename:
        fail(f"{label} must reference a filename in its URL path: {url_str!r}")
    if tag:
        segments = [unquote(seg) for seg in parsed.path.split("/") if seg]
        if len(segments) < 2 or segments[-2] != tag:
            fail(
                f"{label} path does not match release tag {tag!r}: {url_str!r}"
            )
    return url_str, basename


def validate_exact_int_size(raw: object, expected_size: int, label: str) -> None:
    if isinstance(raw, bool) or not isinstance(raw, int) or raw <= 0:
        fail(f"{label} must be a positive integer, got {raw!r}")
    if raw != expected_size:
        fail(f"{label} mismatch: got {raw}, want {expected_size}")


def compute_file_sha256(file_path: str) -> str:
    hasher = hashlib.sha256()
    with open(file_path, "rb") as fh:
        while True:
            chunk = fh.read(65536)
            if not chunk:
                break
            hasher.update(chunk)
    return hasher.hexdigest().lower()


def validate_plain_sha256_hex(raw: object, expected_hex: str, label: str) -> None:
    if not isinstance(raw, str) or not raw.strip():
        fail(f"{label} must be a 64-char hex SHA-256 digest")
    value = raw.strip()
    if not SHA256_PLAIN_RE.match(value):
        fail(f"{label} is not a valid 64-char hex SHA-256 digest: {raw!r}")
    if value.lower() != expected_hex.lower():
        fail(f"{label} mismatch: got {value.lower()}, want {expected_hex.lower()}")


def normalize_checksum_path(name: str) -> str:
    cleaned = name.strip().replace("\\", "/")
    while cleaned.startswith("./"):
        cleaned = cleaned[2:]
    return cleaned


def parse_sha256sums(content: str, filename: str) -> str | None:
    target = normalize_checksum_path(filename)
    if not target:
        return None
    target_base = target.rsplit("/", 1)[-1]
    base_match: str | None = None

    for raw_line in content.replace("\r\n", "\n").split("\n"):
        line = raw_line.strip()
        if not line or line.startswith("#"):
            continue
        match = re.match(r"^([^\s]+)[ \t]+(.*)$", line)
        if not match:
            continue
        digest = match.group(1).lower()
        if not SHA256_PLAIN_RE.match(digest):
            continue
        rest = match.group(2)
        if rest.startswith("*"):
            rest = rest[1:]
        entry = normalize_checksum_path(rest)
        if not entry:
            continue
        if entry == target:
            return digest
        if base_match is None and entry.rsplit("/", 1)[-1] == target_base:
            base_match = digest
    return base_match


def verify_macos_manifest(base_dir: str, ver: str, tag: str = "") -> tuple[str, str, str]:
    manifest_path = os.path.join(base_dir, "update-darwin-arm64.json")
    if not os.path.isfile(manifest_path) or os.path.getsize(manifest_path) == 0:
        fail(f"Missing or empty {manifest_path}")

    try:
        with open(manifest_path, "r", encoding="utf-8") as fh:
            manifest = json.load(fh)
    except Exception as exc:
        fail(f"Invalid JSON in {manifest_path}: {exc}")
        raise AssertionError("unreachable")

    if not isinstance(manifest, dict):
        fail(f"{manifest_path} must contain a JSON object")

    got_version = manifest.get("version")
    if got_version != ver:
        fail(
            f"{manifest_path} version mismatch: got {got_version!r}, want {ver!r}"
        )

    sig2 = manifest.get("signature2")
    if not isinstance(sig2, str) or not sig2.strip():
        fail(f"{manifest_path} missing non-empty 'signature2' field")

    url_str, archive_name = validate_https_url(
        manifest.get("url"), f"{manifest_path} 'url'", tag=tag
    )
    if not archive_name.endswith(".tar.gz"):
        fail(
            f"{manifest_path} url does not reference a .tar.gz archive: {url_str!r}"
        )

    archive_path = os.path.join(base_dir, archive_name)
    if not os.path.isfile(archive_path) or os.path.getsize(archive_path) == 0:
        fail(
            f"Missing or empty macOS archive referenced by {manifest_path}: {archive_path}"
        )

    archive_size = os.path.getsize(archive_path)
    validate_exact_int_size(
        manifest.get("size"), archive_size, f"{manifest_path} 'size'"
    )
    return manifest_path, archive_name, archive_path


def cmd_verify_macos_artifacts(args: argparse.Namespace) -> None:
    ver = os.environ.get("VERSION", "").strip()
    tag = os.environ.get("TAG", "").strip()
    mode = os.environ.get("SIGNING_MODE", "signed").strip() or "signed"
    if mode not in ("signed", "rehearsal"):
        fail(f"Invalid macOS SIGNING_MODE: {mode!r}")

    dmgs = sorted(
        p for p in glob.glob(os.path.join(args.dir, "*.dmg")) if os.path.getsize(p) > 0
    )
    if not dmgs:
        fail(f"Missing non-empty macOS .dmg installer in {args.dir}/")

    if mode == "rehearsal":
        manifests = sorted(glob.glob(os.path.join(args.dir, "update-*.json")))
        if manifests:
            fail(
                f"Unsigned macOS rehearsal must not emit update manifests: "
                f"{[os.path.basename(m) for m in manifests]}"
            )
        print(
            f"Verified macOS rehearsal artifacts: dmg={os.path.basename(dmgs[0])} "
            f"(no update manifests)"
        )
        return

    if not ver:
        fail("VERSION is required to verify signed macOS release artifacts.")

    tarballs = sorted(glob.glob(os.path.join(args.dir, "*.tar.gz")))
    if not tarballs:
        fail(f"Missing macOS .tar.gz update archive in {args.dir}/")

    manifest_path, archive_name, _ = verify_macos_manifest(args.dir, ver, tag=tag)

    print(
        f"Verified macOS release artifacts: manifest={manifest_path}, "
        f"archive={archive_name}, dmg={os.path.basename(dmgs[0])}"
    )


def cmd_check_android_signing(_: argparse.Namespace) -> None:
    manual_draft = env_bool("MANUAL_DRAFT")
    keystore_vars = [
        ("ANDROID_KEYSTORE_BASE64", os.environ.get("ANDROID_KEYSTORE_BASE64", "").strip()),
        (
            "MYGO_ANDROID_KEYSTORE_PASSWORD",
            os.environ.get("MYGO_ANDROID_KEYSTORE_PASSWORD", "").strip(),
        ),
        (
            "MYGO_ANDROID_KEY_PASSWORD",
            os.environ.get("MYGO_ANDROID_KEY_PASSWORD", "").strip(),
        ),
    ]
    missing_keystore = [name for name, val in keystore_vars if not val]

    if manual_draft and len(missing_keystore) == len(keystore_vars):
        mode = "rehearsal"
        notice(
            "Android signing secrets are unset on a manual draft run; "
            "running Android packaging in rehearsal mode (isolated from releases and update feeds)."
        )
        write_github_output({"mode": mode, "signed": "false"})
        print(f"Android signing mode: {mode}")
        return

    expected_raw = os.environ.get("ANDROID_RELEASE_CERT_SHA256", "").strip()
    missing = list(missing_keystore)
    if not expected_raw:
        missing.append("ANDROID_RELEASE_CERT_SHA256")
    if missing:
        fail(f"Missing required Android signing configuration: {' '.join(missing)}")

    normalize_sha256_digest(expected_raw, "ANDROID_RELEASE_CERT_SHA256")
    mode = "signed"
    write_github_output({"mode": mode, "signed": "true"})
    print(f"Android signing mode: {mode}")


def find_apksigner() -> str:
    override = os.environ.get("APKSIGNER_BIN", "").strip()
    if override:
        if os.path.isfile(override) and os.access(override, os.X_OK):
            return override
        fail(f"Configured APKSIGNER_BIN is not executable: {override}")

    found = shutil.which("apksigner")
    if found:
        return found

    sdk = os.environ.get("ANDROID_HOME") or os.environ.get("ANDROID_SDK_ROOT") or ""
    if sdk:
        candidates = glob.glob(os.path.join(sdk, "build-tools", "*", "apksigner"))
        if candidates:
            def version_key(path: str) -> tuple[int, ...]:
                ver_dir = os.path.basename(os.path.dirname(path))
                parts = []
                for token in re.split(r"[^0-9]+", ver_dir):
                    if token:
                        parts.append(int(token))
                return tuple(parts)

            candidates.sort(key=version_key)
            if os.access(candidates[-1], os.X_OK):
                return candidates[-1]

    fail("apksigner not found in PATH or Android SDK build-tools.")
    raise AssertionError("unreachable")


def canonical_signer_id(raw_prefix: str) -> str:
    return re.sub(r"\s+", " ", raw_prefix.rstrip(":").strip())


def parse_apksigner_output(output: str) -> tuple[dict[str, str], dict[str, str]]:
    dns: dict[str, str] = {}
    digests: dict[str, str] = {}
    labels: dict[str, str] = {}
    for line in output.splitlines():
        stripped = line.strip()
        dn_match = SIGNER_DN_RE.match(stripped)
        if dn_match:
            label = canonical_signer_id(dn_match.group(1))
            key = label.lower()
            labels.setdefault(key, label)
            if key in dns:
                fail(f"Duplicate {labels[key]} certificate DN in apksigner output")
            dn_value = dn_match.group(2).strip()
            if not dn_value:
                fail(f"Empty {labels[key]} certificate DN in apksigner output")
            dns[key] = dn_value
            continue
        sha_match = SIGNER_SHA256_RE.match(stripped)
        if sha_match:
            label = canonical_signer_id(sha_match.group(1))
            key = label.lower()
            labels.setdefault(key, label)
            if key in digests:
                fail(f"Duplicate {labels[key]} SHA-256 digest in apksigner output")
            digest_value = sha_match.group(2).strip()
            if not digest_value:
                fail(f"Empty {labels[key]} SHA-256 digest in apksigner output")
            digests[key] = digest_value
    return (
        {labels[k]: v for k, v in dns.items()},
        {labels[k]: v for k, v in digests.items()},
    )


def cmd_verify_android_apk(args: argparse.Namespace) -> None:
    mode = os.environ.get("SIGNING_MODE", "signed").strip() or "signed"
    if mode not in ("signed", "rehearsal"):
        fail(f"Invalid Android SIGNING_MODE: {mode!r}")

    apk_path = args.apk
    if not os.path.isfile(apk_path) or os.path.getsize(apk_path) == 0:
        fail(f"Missing or empty Android APK: {apk_path}")

    apksigner = find_apksigner()
    proc = subprocess.run(
        [apksigner, "verify", "--print-certs", apk_path],
        stdout=subprocess.PIPE,
        stderr=subprocess.STDOUT,
        text=True,
        check=False,
    )
    output = proc.stdout or ""
    if proc.returncode != 0:
        if output:
            print(output, file=sys.stderr)
        fail(f"apksigner verify failed for {apk_path}")

    print(output, end="" if output.endswith("\n") else "\n")
    dns, raw_digests = parse_apksigner_output(output)
    if not dns:
        fail(f"apksigner output did not include a signer certificate DN for {apk_path}")
    if not raw_digests:
        fail(
            f"apksigner output did not include a signer SHA-256 digest for {apk_path}"
        )

    if mode == "rehearsal":
        print(f"Verified rehearsal Android APK structure: {apk_path}")
        return

    expected = normalize_sha256_digest(
        os.environ.get("ANDROID_RELEASE_CERT_SHA256", ""),
        "ANDROID_RELEASE_CERT_SHA256",
    )

    for signer_id, dn in sorted(dns.items()):
        if ANDROID_DEBUG_DN_RE.search(dn):
            fail(f"Refusing to publish debug-signed Android APK ({apk_path}): {signer_id} DN={dn}")

    if set(dns.keys()) != set(raw_digests.keys()):
        fail(
            f"Inconsistent signer entries in apksigner output for {apk_path}: "
            f"DNs={sorted(dns.keys())}, digests={sorted(raw_digests.keys())}"
        )

    normalized_digests: dict[str, str] = {}
    for signer_id, raw_digest in sorted(raw_digests.items()):
        normalized_digests[signer_id] = normalize_sha256_digest(
            raw_digest, f"apksigner {signer_id} SHA-256 digest"
        )

    if len(normalized_digests) != 1:
        fail(
            f"Expected exactly 1 release signer for {apk_path}, found {len(normalized_digests)} "
            f"(unexpected signer identities: {sorted(normalized_digests.values())})"
        )

    ((signer_id, actual_digest),) = normalized_digests.items()
    if actual_digest != expected:
        fail(
            f"Android APK signer SHA-256 mismatch for {apk_path}: "
            f"{signer_id} digest {actual_digest} does not match expected ANDROID_RELEASE_CERT_SHA256"
        )

    print(
        f"Verified Android APK release signer identity: {signer_id} matches ANDROID_RELEASE_CERT_SHA256"
    )


def cmd_verify_publish_artifacts(args: argparse.Namespace) -> None:
    ver = os.environ.get("VERSION", "").strip()
    tag = os.environ.get("TAG", "").strip()
    is_rehearsal = env_bool("IS_REHEARSAL")
    dist_dir = args.dir

    if is_rehearsal:
        manifests = sorted(glob.glob(os.path.join(dist_dir, "update-*.json")))
        if manifests:
            fail(
                f"Rehearsal bundle must not contain update feed manifests: "
                f"{[os.path.basename(m) for m in manifests]}"
            )
        dmgs = sorted(
            p for p in glob.glob(os.path.join(dist_dir, "*.dmg")) if os.path.getsize(p) > 0
        )
        apks = sorted(
            p for p in glob.glob(os.path.join(dist_dir, "*.apk")) if os.path.getsize(p) > 0
        )
        if not dmgs:
            fail(f"Missing non-empty macOS .dmg in rehearsal bundle {dist_dir}/")
        if not apks:
            fail(f"Missing non-empty Android .apk in rehearsal bundle {dist_dir}/")
        print(
            f"Verified rehearsal dist/ artifacts: dmg={os.path.basename(dmgs[0])}, "
            f"apk={os.path.basename(apks[0])} (no update feeds)"
        )
        return

    if not ver:
        fail("VERSION is required to verify signed publish artifacts.")

    darwin_manifest_path, _, darwin_archive_path = verify_macos_manifest(
        dist_dir, ver, tag=tag
    )

    android_manifest_path = os.path.join(dist_dir, "update-android.json")
    if not os.path.isfile(android_manifest_path) or os.path.getsize(android_manifest_path) == 0:
        fail(f"Missing or empty {android_manifest_path}")
    try:
        with open(android_manifest_path, "r", encoding="utf-8") as fh:
            android_manifest = json.load(fh)
    except Exception as exc:
        fail(f"Invalid JSON in {android_manifest_path}: {exc}")
        return
    if not isinstance(android_manifest, dict):
        fail(f"{android_manifest_path} must contain a JSON object")
    if android_manifest.get("version") != ver:
        fail(
            f"{android_manifest_path} version mismatch: got {android_manifest.get('version')!r}, want {ver!r}"
        )
    apk_name = android_manifest.get("apkName")
    if (
        not isinstance(apk_name, str)
        or not apk_name.strip()
        or apk_name != apk_name.strip()
        or os.path.basename(apk_name) != apk_name
        or not apk_name.endswith(".apk")
    ):
        fail(f"{android_manifest_path} missing valid 'apkName': {apk_name!r}")
    apk_path = os.path.join(dist_dir, apk_name)
    if not os.path.isfile(apk_path) or os.path.getsize(apk_path) == 0:
        fail(f"Missing or empty Android APK in {dist_dir}/: {apk_name}")

    apk_size = os.path.getsize(apk_path)
    apk_sha256 = compute_file_sha256(apk_path)

    _, apk_url_name = validate_https_url(
        android_manifest.get("apkUrl"), f"{android_manifest_path} 'apkUrl'", tag=tag
    )
    if apk_url_name != apk_name:
        fail(
            f"{android_manifest_path} 'apkUrl' filename mismatch: got {apk_url_name!r}, want {apk_name!r}"
        )
    validate_exact_int_size(
        android_manifest.get("apkSize"), apk_size, f"{android_manifest_path} 'apkSize'"
    )
    validate_plain_sha256_hex(
        android_manifest.get("sha256"), apk_sha256, f"{android_manifest_path} 'sha256'"
    )

    apks_map = android_manifest.get("apks")
    if not isinstance(apks_map, dict):
        fail(f"{android_manifest_path} missing 'apks' object")
    arm64_entry = apks_map.get("arm64")
    if not isinstance(arm64_entry, dict):
        fail(f"{android_manifest_path} missing 'apks.arm64' object")
    _, arm64_url_name = validate_https_url(
        arm64_entry.get("url"), f"{android_manifest_path} 'apks.arm64.url'", tag=tag
    )
    if arm64_url_name != apk_name:
        fail(
            f"{android_manifest_path} 'apks.arm64.url' filename mismatch: "
            f"got {arm64_url_name!r}, want {apk_name!r}"
        )
    if "name" in arm64_entry and arm64_entry.get("name") != apk_name:
        fail(
            f"{android_manifest_path} 'apks.arm64.name' mismatch: "
            f"got {arm64_entry.get('name')!r}, want {apk_name!r}"
        )
    validate_exact_int_size(
        arm64_entry.get("size"), apk_size, f"{android_manifest_path} 'apks.arm64.size'"
    )
    validate_plain_sha256_hex(
        arm64_entry.get("sha256"),
        apk_sha256,
        f"{android_manifest_path} 'apks.arm64.sha256'",
    )

    sums_path = os.path.join(dist_dir, "SHA256SUMS")
    if not os.path.isfile(sums_path) or os.path.getsize(sums_path) == 0:
        fail(f"Missing or empty {sums_path}")
    try:
        with open(sums_path, "r", encoding="utf-8") as fh:
            sums_content = fh.read()
    except Exception as exc:
        fail(f"Unable to read {sums_path}: {exc}")
        return
    sums_digest = parse_sha256sums(sums_content, apk_name)
    if not sums_digest:
        fail(f"{sums_path} missing valid SHA-256 entry for {apk_name}")
    if sums_digest != apk_sha256:
        fail(
            f"{sums_path} SHA-256 mismatch for {apk_name}: got {sums_digest}, want {apk_sha256}"
        )

    print(
        f"Verified dist/ artifacts: {darwin_manifest_path}, {darwin_archive_path}, "
        f"{android_manifest_path}, {apk_path}, {sums_path}"
    )


def run_gh(gh_bin: str, args: Iterable[str]) -> subprocess.CompletedProcess[str]:
    return subprocess.run(
        [gh_bin, *args],
        stdout=subprocess.PIPE,
        stderr=subprocess.PIPE,
        text=True,
        check=False,
    )


def cmd_publish_release(args: argparse.Namespace) -> None:
    is_rehearsal = env_bool("IS_REHEARSAL")
    tag = os.environ.get("TAG", "").strip()
    if is_rehearsal:
        notice(
            f"Skipping GitHub Release mutation for {tag or '<tag>'}: "
            "unsigned rehearsal artifacts are isolated as workflow artifacts only."
        )
        return

    if not tag:
        fail("TAG is required to publish a GitHub Release.")

    prerelease = env_bool("PRERELEASE")
    keep_draft = env_bool("KEEP_DRAFT")
    gh_bin = os.environ.get("GH_BIN", "gh").strip() or "gh"

    view = run_gh(gh_bin, ["release", "view", tag, "--json", "isDraft"])
    if view.returncode == 0:
        try:
            meta = json.loads(view.stdout or "{}")
        except Exception as exc:
            fail(f"Unable to parse `gh release view {tag} --json isDraft` output: {exc}")
            return
        is_draft = meta.get("isDraft")
        if not isinstance(is_draft, bool):
            fail(f"Unexpected `gh release view {tag}` JSON payload: {view.stdout!r}")
        if keep_draft and not is_draft:
            fail(
                f"Refusing to overwrite existing published release {tag} from a manual draft run."
            )
    else:
        create_args = ["release", "create", tag, "--draft", "--title", tag, "--generate-notes"]
        if args.notes_file and os.path.isfile(args.notes_file) and os.path.getsize(args.notes_file) > 0:
            with open(args.notes_file, "r", encoding="utf-8") as fh:
                create_args.extend(["--notes", fh.read()])
        if prerelease:
            create_args.append("--prerelease")
        created = run_gh(gh_bin, create_args)
        if created.returncode != 0:
            fail(f"gh release create {tag} failed: {created.stderr.strip() or created.stdout.strip()}")

    payloads: list[str] = []
    manifests: list[str] = []
    for entry in sorted(os.listdir(args.dir)):
        full_path = os.path.join(args.dir, entry)
        if not os.path.isfile(full_path):
            continue
        if entry.startswith("update-") and entry.endswith(".json"):
            manifests.append(full_path)
        else:
            payloads.append(full_path)

    # Upload binaries, installers, deltas, and checksums before manifests.
    if payloads:
        up = run_gh(gh_bin, ["release", "upload", tag, "--clobber", *payloads])
        if up.returncode != 0:
            fail(f"gh release upload payloads failed: {up.stderr.strip() or up.stdout.strip()}")
    if manifests:
        up = run_gh(gh_bin, ["release", "upload", tag, "--clobber", *manifests])
        if up.returncode != 0:
            fail(f"gh release upload manifests failed: {up.stderr.strip() or up.stdout.strip()}")

    if not keep_draft:
        edit_args = ["release", "edit", tag, "--draft=false"]
        if prerelease:
            edit_args.append("--prerelease")
        edited = run_gh(gh_bin, edit_args)
        if edited.returncode != 0:
            fail(f"gh release edit {tag} failed: {edited.stderr.strip() or edited.stdout.strip()}")


def main(argv: list[str] | None = None) -> None:
    parser = argparse.ArgumentParser(description="Folio release CI gate helper")
    sub = parser.add_subparsers(dest="command", required=True)

    p_macos_sign = sub.add_parser("check-macos-signing")
    p_macos_sign.set_defaults(func=cmd_check_macos_signing)

    p_macos_art = sub.add_parser("verify-macos-artifacts")
    p_macos_art.add_argument("--dir", default="release-macos")
    p_macos_art.set_defaults(func=cmd_verify_macos_artifacts)

    p_android_sign = sub.add_parser("check-android-signing")
    p_android_sign.set_defaults(func=cmd_check_android_signing)

    p_android_apk = sub.add_parser("verify-android-apk")
    p_android_apk.add_argument("--apk", required=True)
    p_android_apk.set_defaults(func=cmd_verify_android_apk)

    p_pub_art = sub.add_parser("verify-publish-artifacts")
    p_pub_art.add_argument("--dir", default="dist")
    p_pub_art.set_defaults(func=cmd_verify_publish_artifacts)

    p_pub_rel = sub.add_parser("publish-release")
    p_pub_rel.add_argument("--dir", default="dist")
    p_pub_rel.add_argument("--notes-file", default="release-downloads.md")
    p_pub_rel.set_defaults(func=cmd_publish_release)

    args = parser.parse_args(argv)
    args.func(args)


if __name__ == "__main__":
    main()
