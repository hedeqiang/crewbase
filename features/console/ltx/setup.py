"""Install the pinned local video runtime and weights in the current cache.
Called only by the owner-initiated installer. No user-supplied commands or URLs.
"""
import concurrent.futures
import hashlib
from pathlib import Path
import shutil
import sys
import tarfile
import tempfile
import time
import urllib.request

RELEASE = "0.50.0"
ENGINE = Path("ComfyUI-" + RELEASE)
ARCHIVE = "https://codeload.github.com/Comfy-Org/ComfyUI/tar.gz/refs/tags/v" + RELEASE
CHECKSUM = "c191c43fdf60f40005f546c9a7c4e140a576fc6e655269049ab58264eaba80cb"
MODELS = [
    ("checkpoints", "Lightricks/LTX-Video", "ltxv-2b-0.9.8-distilled.safetensors",
     6340744492, "76aa8c4786af752fa6f951947129d5290c3c6c0b2fadcadea6b5e114ae2cad8f"),
    ("text_encoders", "comfyanonymous/flux_text_encoders", "t5xxl_fp16.safetensors",
     9787841024, "6e480b09fae049a72d2a8c5fbccb8d3e92febeb233bbe9dfe7256958a9167635"),
]


def matches(path, expected):
    if not path.is_file():
        return False
    with path.open("rb") as f:
        return hashlib.file_digest(f, "sha256").hexdigest() == expected


def install_engine():
    if not (ENGINE / "main.py").is_file():
        with tempfile.TemporaryDirectory(dir=".") as temp:
            archive = Path(temp) / "release.tar.gz"
            with urllib.request.urlopen(ARCHIVE, timeout=90) as response, archive.open("wb") as dst:
                shutil.copyfileobj(response, dst)
            if not matches(archive, CHECKSUM):
                raise ValueError("ComfyUI archive checksum mismatch")
            with tarfile.open(archive) as f:
                f.extractall(temp, filter="data")
            (Path(temp) / ENGINE).rename(ENGINE)
    requirements = (ENGINE / "requirements.txt").read_text(encoding="utf-8")
    # We use the queue and built-in nodes, not the workflow gallery.
    pinned = {"torch": "torch==2.16.0", "torchvision": "torchvision==0.29.2",
              "av>=17.1.0": "av==19.1.0", "transformers>=4.50.3": "transformers==5.27.1"}
    Path("requirements.txt").write_text("\n".join(
        pinned.get(line, line) for line in requirements.splitlines()
        if not line.startswith(("comfyui-workflow-templates", "comfyui-embedded-docs"))
    ) + "\n", encoding="utf-8")


def install_weights(source):
    # Persist completed ranges for cancellation, connection drops and restarts.
    # Only a complete, verified file is visible to the engine.
    for folder, repo, name, size, digest in MODELS:
        target = Path("models") / folder / name
        if matches(target, digest):
            continue
        target.parent.mkdir(parents=True, exist_ok=True)
        parts = Path("downloads") / name
        parts.mkdir(parents=True, exist_ok=True)
        url = ("https://www.modelscope.cn/models/" + repo + "/resolve/master/" if source == "modelscope"
               else "https://huggingface.co/" + repo + "/resolve/main/") + name
        block = 32 * 1024 * 1024

        def fetch(offset):
            dest = parts / str(offset)
            end = min(offset + block, size)
            for attempt in range(5):
                start = offset + (dest.stat().st_size if dest.exists() else 0)
                if start == end:
                    return dest
                if start > end:
                    dest.unlink()
                    start = offset
                try:
                    req = urllib.request.Request(url, headers={"Range": f"bytes={start}-{end-1}"})
                    with urllib.request.urlopen(req, timeout=90) as response, dest.open("ab") as f:
                        if response.status != 206 or response.headers["Content-Range"] != f"bytes {start}-{end-1}/{size}":
                            raise OSError("server did not honor range")
                        shutil.copyfileobj(response, f)
                    if dest.stat().st_size == end - offset:
                        return dest
                    raise OSError("short read")
                except OSError:
                    if attempt == 4:
                        raise
                    time.sleep(2 ** attempt)

        tmp = target.with_suffix(".partial")
        tmp.unlink(missing_ok=True)
        cached = sum(p.stat().st_size for p in parts.iterdir() if p.name.isdecimal())
        if shutil.disk_usage(".").free < size * 2 - min(size, cached) + 1024**3:
            raise OSError("insufficient disk space")
        with concurrent.futures.ThreadPoolExecutor(max_workers=8) as pool:
            files = list(pool.map(fetch, range(0, size, block)))
        with tmp.open("wb") as dst:
            for part in files:
                with part.open("rb") as f:
                    shutil.copyfileobj(f, dst)
        if not matches(tmp, digest):
            tmp.unlink()
            shutil.rmtree(parts)
            raise ValueError("model checksum mismatch")
        tmp.replace(target)
        shutil.rmtree(parts)


if __name__ == "__main__":
    if sys.argv[1] == "engine":
        install_engine()
    else:
        install_weights(sys.argv[1])
