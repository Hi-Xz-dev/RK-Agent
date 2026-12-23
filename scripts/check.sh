#!/usr/bin/env bash
set -euo pipefail

cd "$(dirname "$0")/.."

echo 'Go static analysis and tests'
go vet -mod=readonly ./...
go test -mod=readonly -race ./...

echo 'Python evaluation and script checks'
python3 -B -m unittest discover -v

echo 'Python and browser script syntax'
python3 -B - <<'PY'
import ast
from pathlib import Path
import re
import subprocess

for script in sorted(Path(".").glob("*.py")):
    ast.parse(script.read_text(encoding="utf-8"), filename=str(script))

web = Path("internal/web")
for script in sorted(web.glob("*.js")):
    subprocess.run(["node", "--check", str(script)], check=True)

page = web / "web.html"
scripts = re.findall(r"<script\b[^>]*>(.*?)</script\s*>", page.read_text(encoding="utf-8"), re.I | re.S)
for index, inline in enumerate(scripts, 1):
    if inline.strip():
        print(f"{page} inline script {index}", flush=True)
        subprocess.run(["node", "--check"], input=inline, text=True, check=True)
PY
