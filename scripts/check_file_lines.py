"""检查前后端源码的物理行数，含空行和注释，超限时退出码为 1。"""

import argparse
import os
import re
import subprocess
from pathlib import Path

SOURCE_LIMIT = 800
TEST_LIMIT = 1200
SOURCE_TYPES = {
    ".go", ".sql", ".vue", ".css", ".html", ".ts", ".tsx", ".js", ".jsx",
    ".mjs", ".cjs", ".mts", ".cts", ".py", ".sh", ".ps1",
}
GENERATED_HEADER = re.compile(
    rb"^\s*(?://|/\*+|\*|#|--|<!--)\s*(?:Code generated .* DO NOT EDIT\.|@generated\b|auto[- ]generated\b)",
    re.IGNORECASE,
)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("project", nargs="?", choices=["backend", "frontend"])
    project = parser.parse_args().project
    root = Path(__file__).resolve().parents[1]
    paths = subprocess.check_output(
        ["git", "ls-files", "-z", "--cached", "--others", "--exclude-standard",
         "--", *([project] if project else ["backend", "frontend"])],
        cwd=root,
    )
    checked = violations = 0
    for name in paths.split(b"\0")[:-1]:
        relative = Path(os.fsdecode(name))
        path = root / relative
        # 仅检查源码，依赖锁、数据和文档不在范围内。
        if path.suffix not in SOURCE_TYPES or path.name.startswith(".env"):
            continue
        if path.is_symlink() or not path.is_file():
            continue
        if path.stem.endswith((".generated", "_generated", ".gen", "_gen", ".pb")):
            continue
        lines = path.read_bytes().splitlines()
        if any(GENERATED_HEADER.match(line) for line in lines[:10]):
            continue
        checked += 1
        is_test = (
            path.stem.endswith(("_test", ".test", ".spec"))
            or bool({"test", "tests", "__tests__"}.intersection(relative.parts))
        )
        limit = TEST_LIMIT if is_test else SOURCE_LIMIT
        if len(lines) > limit:
            violations += 1
            print(f"{relative}: {len(lines)} 行，超过 {limit} 行上限")
    print(f"检查了 {checked} 个源码和测试文件，{violations} 个超限")
    return int(violations > 0)


if __name__ == "__main__":
    raise SystemExit(main())
