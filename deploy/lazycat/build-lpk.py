#!/usr/bin/env python3
"""Render and build a LazyCat Microserver (.lpk) package for Auralis.

Keeps personal package IDs, domains, registry paths, and credentials out of Git.
Pass values via --profile <json> or environment variables.
"""
from __future__ import annotations

import argparse
import hashlib
import json
import os
from pathlib import Path
import shutil
import subprocess
import sys
import tarfile
import tempfile

HERE = Path(__file__).resolve().parent
REPO_ROOT = HERE.parents[1]
ICON_SOURCE = REPO_ROOT / "client_desktop" / "src-tauri" / "icons" / "icon.png"


def load_profile(path: str | None) -> dict:
    if path:
        return json.loads(Path(path).read_text(encoding="utf-8"))
    return {}


def resolve_cli(cli_root: str | None) -> list[str]:
    node = shutil.which("node")
    if cli_root:
        candidate = Path(cli_root).resolve() / "scripts" / "cli.js"
        if candidate.is_file() and node:
            return [node, str(candidate)]
        raise SystemExit(f"lzc-cli not found under {cli_root}")
    for env_key in ("LZC_CLI_ROOT",):
        if os.environ.get(env_key):
            return resolve_cli(os.environ[env_key])
    direct = shutil.which("lzc-cli")
    if direct:
        return [direct]
    for rel in (".tools/node_modules/@lazycatcloud/lzc-cli", ".build-tools/node_modules/@lazycatcloud/lzc-cli"):
        cand = REPO_ROOT / rel / "scripts" / "cli.js"
        if cand.is_file() and node:
            return [node, str(cand)]
    raise SystemExit("lzc-cli not found; pass --lzc-cli-root or set LZC_CLI_ROOT")


def render(template: str, mapping: dict[str, str]) -> str:
    out = template
    for key, val in mapping.items():
        out = out.replace(f"__{key}__", str(val))
    leftovers = [tok for tok in mapping if f"__{tok}__" in out]
    if leftovers:
        raise SystemExit(f"Unrendered template placeholders: {leftovers}")
    return out


def main() -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--profile", help="Path to JSON profile (kept outside Git)")
    parser.add_argument("--lzc-cli-root", help="Path to @lazycatcloud/lzc-cli package root")
    parser.add_argument("--output", help="Output .lpk path")
    parser.add_argument("--image", help="Override LazyCat registry image ref")
    parser.add_argument("--version", help="Override LPK version")
    args = parser.parse_args()

    prof = load_profile(args.profile)
    package_id = prof.get("package_id") or os.environ.get("AURALIS_LZC_PACKAGE_ID") or "io.github.fanhuadesenlinnn.auralis"
    version = args.version or prof.get("version") or os.environ.get("AURALIS_LZC_VERSION") or "1.0.0"
    subdomain = prof.get("subdomain") or os.environ.get("AURALIS_LZC_SUBDOMAIN") or "auralis"
    image = args.image or prof.get("image") or os.environ.get("AURALIS_LZC_IMAGE")
    if not image:
        raise SystemExit("Missing LazyCat image ref (set 'image' in profile, --image, or AURALIS_LZC_IMAGE)")
    if not image.startswith("registry.lazycat.cloud/"):
        raise SystemExit(f"LazyCat LPK image must use registry.lazycat.cloud/*, got: {image}")

    admin_user = prof.get("admin_user") or os.environ.get("AURALIS_ADMIN_USER") or "admin"
    public_url = (prof.get("public_url") or os.environ.get("AURALIS_PUBLIC_URL") or "").rstrip("/")
    allowed_origins = prof.get("allowed_origins") or os.environ.get("AURALIS_ALLOWED_ORIGINS") or public_url
    if not public_url:
        raise SystemExit("Missing public_url in profile or AURALIS_PUBLIC_URL")
    if not allowed_origins:
        allowed_origins = public_url
    lyrics_scraper_enabled = str(prof.get("lyrics_scraper_enabled", True)).lower()
    music_bind = prof.get("music_bind") or os.environ.get("AURALIS_LZC_MUSIC_BIND") or "/lzcapp/var/music:/music"
    # Default to root (0:0) on LazyCat so the app can read/write /lzcapp/run/mnt/home/*/Music
    # without altering host document directory ownership managed by lzcos.
    puid = str(prof.get("puid") if prof.get("puid") is not None else os.environ.get("AURALIS_PUID", "0"))
    pgid = str(prof.get("pgid") if prof.get("pgid") is not None else os.environ.get("AURALIS_PGID", "0"))

    if not ICON_SOURCE.is_file():
        raise SystemExit(f"Missing icon source: {ICON_SOURCE}")

    cli = resolve_cli(args.lzc_cli_root)
    mapping = {
        "PACKAGE_ID": package_id,
        "VERSION": version,
        "SUBDOMAIN": subdomain,
        "IMAGE": image,
        "ADMIN_USER": admin_user,
        "PUBLIC_URL": public_url,
        "ALLOWED_ORIGINS": allowed_origins,
        "LYRICS_SCRAPER_ENABLED": lyrics_scraper_enabled,
        "MUSIC_BIND": music_bind,
        "PUID": puid,
        "PGID": pgid,
    }

    default_out = HERE / "dist" / f"auralis-{version}-amd64.lpk"
    output = Path(args.output).resolve() if args.output else default_out
    output.parent.mkdir(parents=True, exist_ok=True)

    with tempfile.TemporaryDirectory(prefix="auralis-lpk-") as tmp:
        stage = Path(tmp)
        (stage / "content").mkdir()
        (stage / "package.yml").write_text(
            render((HERE / "package.yml.tpl").read_text(encoding="utf-8"), mapping),
            encoding="utf-8",
        )
        (stage / "lzc-manifest.yml").write_text(
            render((HERE / "lzc-manifest.yml.tpl").read_text(encoding="utf-8"), mapping),
            encoding="utf-8",
        )
        shutil.copy2(HERE / "lzc-build.yml", stage / "lzc-build.yml")
        shutil.copy2(ICON_SOURCE, stage / "icon.png")

        subprocess.run(cli + ["project", "release", "-f", "lzc-build.yml", "-o", str(output)], cwd=stage, check=True)
        subprocess.run(cli + ["lpk", "lint", str(output)], cwd=stage, check=True)

    with tarfile.open(output) as arc:
        names = arc.getnames()
        bad = [n for n in names if n.endswith(".env") or "credentials" in n or "secrets.json" in n]
        if bad:
            raise SystemExit(f"Refusing LPK containing unexpected sensitive paths: {bad}")

    sha = hashlib.sha256(output.read_bytes()).hexdigest()
    (output.parent / f"{output.name}.sha256").write_text(f"{sha}  {output.name}\n", encoding="utf-8")
    print(f"LPK_OK {output}")
    print(f"SHA256 {sha}")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
