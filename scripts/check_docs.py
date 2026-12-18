"""Validate release notes and version references from the repository root."""
import re
from pathlib import Path

source = Path("cmd/opcua-ai/main.go").read_text(encoding="utf-8")
version = re.search(r'^var version = "([0-9]+[.][0-9]+[.][0-9]+)"$', source, re.M)[1]
notes = Path(f"docs/releases/v{version}.md")
lines = notes.read_text(encoding="utf-8").splitlines()
if not lines or lines[0] != f"# OPC UA AI Studio v{version}" or not any(line.strip() for line in lines[1:]):
    raise SystemExit(f"Invalid release notes in {notes}")
for name, pattern in [
    ("README.md", 'docs/releases/v{version}.md'),
    ("cmd/opcua-web/main.go", 'var version = "{version}"'),
    (".github/release-request.json", '"version": "{version}"'),
]:
    if pattern.format(version=version) not in Path(name).read_text(encoding="utf-8"):
        raise SystemExit(f"Missing version {version} in {name}")
print(f"Release documentation OK for {version}")
