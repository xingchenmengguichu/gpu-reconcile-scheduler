#!/usr/bin/env python3
"""Check active documentation style and current-status truth.

The checker reads an active-document manifest (default:
hack/doc-style-files.txt) and checks three things:

1. Normal prose paragraphs, including blockquotes, stay within the word limit
   (default 120). Fenced code, tables, headings, link-only list items, and
   HTML details blocks are skipped.
2. Path-specific stale current claims are absent, such as an old VERSION,
   an unpublished image claim, or a legacy console row presented as current.
3. A README VERSION claim matches the VERSION file and never names 0.0.7.

Historical pages, evidence pages, release records, and archive files are
exempt. Current documents are listed in hack/doc-style-files.txt. Standard
library only.
"""

from __future__ import annotations

import argparse
import re
import sys
import tempfile
from pathlib import Path

DEFAULT_MAX_WORDS = 120

FENCE_RE = re.compile(r"^\s{0,3}(`{3,}|~{3,})")
HEADING_RE = re.compile(r"^\s{0,3}#{1,6}(?:\s+|$)")
TABLE_RE = re.compile(r"^\s*\|")
HR_RE = re.compile(r"^\s{0,3}(?:(?:\*\s*){3,}|(?:-\s*){3,}|(?:_\s*){3,})$")
LIST_RE = re.compile(r"^(\s{0,3})([-+*]|\d+[.)])\s+(.*)$")
QUOTE_RE = re.compile(r"^\s{0,3}>\s?(.*)$")
DETAILS_OPEN_RE = re.compile(r"<details\b", re.I)
DETAILS_CLOSE_RE = re.compile(r"</details\s*>", re.I)
LINK_RE = re.compile(r"!?\[([^\]]*)\]\([^)]*\)")
LINK_ITEM_RE = re.compile(r"!?\[[^\]]*\]\([^)]*\)")
TOKEN_RE = re.compile(
    r"[A-Za-z0-9](?:[A-Za-z0-9._/%+\-]*[A-Za-z0-9])?|[\u3400-\u4dbf\u4e00-\u9fff]"
)
VERSION_CLAIM_RE = re.compile(
    r"(?i)`?VERSION`?\s*(?:is|为|[:=])\s*`?(\d+\.\d+\.\d+)`?"
)
VERSION_FILE_RE = re.compile(r"^\d+\.\d+\.\d+$")

GLOBAL_STALE_RULES = [
    (
        "image-not-published",
        re.compile(r"(?i)\bimage (?:is )?not published\b"),
        "stale claim: image is not published",
    ),
    (
        "image-not-published-zh",
        re.compile(r"镜像(?:尚未|未|没有)发布"),
        "stale claim: image is not published",
    ),
    (
        "console-beta",
        re.compile(r"(?i)\bconsole\s*(?:\|\s*)?beta\b"),
        "stale claim: operator console is Beta",
    ),
    (
        "console-beta-zh",
        re.compile(r"操作台[^。\n]{0,20}beta", re.I),
        "stale claim: operator console is Beta",
    ),
    (
        "no-published-registry-image",
        re.compile(r"(?i)\bno published registry image\b"),
        "stale claim: no published registry image",
    ),
    (
        "go-badge-covers",
        re.compile(r"(?i)\bgo\s*1\.24\+\s*badge\s+covers\b"),
        "stale claim: Go badge covers the root module",
    ),
    (
        "old-release-current",
        re.compile(r"(?i)\bv0\.0\.7\s+(?:was|is)\s+published\b"),
        "stale claim: v0.0.7 is the current release",
    ),
    (
        "old-release-current-zh",
        re.compile(r"v0\.0\.7\s*已[^\n]{0,12}发布"),
        "stale claim: v0.0.7 is the current release",
    ),
    (
        "old-version-current",
        re.compile(r"(?i)`?VERSION`?\s*(?:is|为|[:=])\s*`?0\.0\.7\b"),
        "stale claim: VERSION is 0.0.7",
    ),
]

PATH_STALE_RULES = {
    "README.md": [
        (
            "dated-status-snapshot",
            re.compile(r"(?i)branch, release, and build state \(2026-12-17\)"),
            "stale current claim: dated 2026-12-17 status snapshot",
        ),
        (
            "historical-inventory-as-current",
            re.compile(r"(?i)historical inventory \(2026-12-21\)"),
            "historical inventory is inline instead of linked",
        ),
        (
            "historical-gap-ledger-as-current",
            re.compile(r"(?i)historical gap ledger \(2026-12-21\)"),
            "historical gap ledger is inline instead of linked",
        ),
    ],
    "README.zh-CN.md": [
        (
            "dated-status-snapshot-zh",
            re.compile(r"历史分支、发布与构建状态（2026-12-17）"),
            "stale current claim: dated 2026-12-17 status snapshot",
        ),
        (
            "historical-inventory-as-current-zh",
            re.compile(r"历史清单（2026-12-21）"),
            "historical inventory is inline instead of linked",
        ),
        (
            "historical-gap-ledger-as-current-zh",
            re.compile(r"历史缺口台账（2026-12-21）"),
            "historical gap ledger is inline instead of linked",
        ),
    ],
}


class Finding:
    def __init__(self, path: str, line: int, rule: str, message: str) -> None:
        self.path = path
        self.line = line
        self.rule = rule
        self.message = message

    def key(self) -> tuple[str, int, str, str]:
        return (self.path, self.line, self.rule, self.message)

    def __str__(self) -> str:
        return f"{self.path}:{self.line}: {self.rule}: {self.message}"


def normalize(relative: str) -> str:
    return relative.replace("\\", "/")


def is_historical_exempt(relative: str) -> bool:
    path = normalize(relative)
    name = path.rsplit("/", 1)[-1]
    if name == "CHANGELOG.md" or name.endswith("-archive.md"):
        return True
    return path.startswith(
        (
            "evidence/",
            "experiments/",
            "docs/operations/releases/",
            "docs/research/",
        )
    )


def load_manifest(path: Path) -> list[str]:
    entries = []
    for raw in path.read_text(encoding="utf-8").splitlines():
        line = raw.strip()
        if not line or line.startswith("#"):
            continue
        entries.append(normalize(line))
    return entries


def is_link_list_item(content: str) -> bool:
    if not LINK_ITEM_RE.search(content):
        return False
    remainder = LINK_ITEM_RE.sub("", content)
    remainder = re.sub(r"[·,;|/—–\-]+", " ", remainder)
    remainder = re.sub(r"\b(?:and|or)\b", " ", remainder, flags=re.I)
    return remainder.strip() == ""


def count_words(text: str) -> int:
    text = LINK_RE.sub(r"\1", text)
    text = re.sub(r"<[^>]+>", " ", text)
    return len(TOKEN_RE.findall(text))


def iter_paragraphs(text: str):
    """Yield (line_number, kind, text) for prose paragraphs and list items."""
    lines = text.splitlines()
    buffer: list[str] = []
    start_line = 0
    kind = None
    in_fence = False
    fence_char = ""
    fence_len = 0
    in_details = False
    in_front_matter = False
    link_item_indent = None

    def flush():
        nonlocal buffer, start_line, kind
        if buffer:
            yield start_line, kind or "paragraph", " ".join(buffer)
        buffer = []
        start_line = 0
        kind = None

    for number, raw_line in enumerate(lines, start=1):
        line = raw_line.rstrip("\r")
        stripped = line.strip()

        if in_fence:
            match = FENCE_RE.match(line)
            if (
                match
                and match.group(1)[0] == fence_char
                and len(match.group(1)) >= fence_len
            ):
                in_fence = False
            continue

        if in_details:
            if DETAILS_CLOSE_RE.search(line):
                in_details = False
            continue

        if number == 1 and stripped == "---":
            in_front_matter = True
            continue
        if in_front_matter:
            if stripped == "---":
                in_front_matter = False
            continue

        if not stripped:
            yield from flush()
            link_item_indent = None
            continue

        fence = FENCE_RE.match(line)
        if fence:
            yield from flush()
            in_fence = True
            fence_char = fence.group(1)[0]
            fence_len = len(fence.group(1))
            continue

        if DETAILS_OPEN_RE.search(line):
            yield from flush()
            if not DETAILS_CLOSE_RE.search(line):
                in_details = True
            continue

        if HEADING_RE.match(line) or TABLE_RE.match(line) or HR_RE.match(line):
            yield from flush()
            link_item_indent = None
            continue

        list_match = LIST_RE.match(line)
        if list_match:
            yield from flush()
            link_item_indent = None
            indent = len(list_match.group(1))
            content = list_match.group(3)
            if is_link_list_item(content):
                link_item_indent = indent
                continue
            buffer = [content]
            start_line = number
            kind = "list"
            continue

        quote_match = QUOTE_RE.match(line)
        if quote_match:
            content = quote_match.group(1)
            if kind != "quote":
                yield from flush()
                link_item_indent = None
            if not content.strip():
                yield from flush()
                continue
            if kind == "quote":
                buffer.append(content.strip())
            else:
                buffer = [content.strip()]
                start_line = number
                kind = "quote"
            continue

        if link_item_indent is not None:
            if line[:1].isspace():
                continue
            link_item_indent = None

        if kind == "quote":
            yield from flush()
            kind = None
        if kind == "list" and line[:1].isspace():
            buffer.append(stripped)
            continue
        if kind == "paragraph":
            buffer.append(stripped)
            continue
        yield from flush()
        buffer = [stripped]
        start_line = number
        kind = "paragraph"

    yield from flush()


def line_number(text: str, offset: int) -> int:
    return text.count("\n", 0, offset) + 1


def check_repository(root: Path, manifest_path: Path, max_words: int):
    findings: list[Finding] = []
    entries = load_manifest(manifest_path)
    if not entries:
        findings.append(
            Finding(normalize(str(manifest_path)), 1, "manifest", "manifest has no entries")
        )

    version_path = root / "VERSION"
    current_version = None
    if version_path.is_file():
        current_version = version_path.read_text(encoding="utf-8").strip()
        if not VERSION_FILE_RE.match(current_version):
            findings.append(
                Finding(
                    "VERSION",
                    1,
                    "version-file",
                    f"VERSION has an unexpected value: {current_version!r}",
                )
            )
            current_version = None
    else:
        findings.append(Finding("VERSION", 1, "version-file", "VERSION file is missing"))

    checked = 0
    exempt = 0
    for relative in entries:
        path = root / relative
        if not path.is_file():
            findings.append(Finding(relative, 1, "manifest", "file does not exist"))
            continue
        if is_historical_exempt(relative):
            exempt += 1
            continue

        checked += 1
        text = path.read_text(encoding="utf-8")

        for start, kind, paragraph in iter_paragraphs(text):
            words = count_words(paragraph)
            if words > max_words:
                findings.append(
                    Finding(
                        relative,
                        start,
                        "paragraph-length",
                        f"{kind} paragraph has {words} words (limit {max_words})",
                    )
                )

        rules = list(GLOBAL_STALE_RULES) + list(PATH_STALE_RULES.get(relative, []))
        for rule_id, regex, message in rules:
            for match in regex.finditer(text):
                findings.append(
                    Finding(
                        relative,
                        line_number(text, match.start()),
                        "stale-claim",
                        f"{message} [{rule_id}]",
                    )
                )

        if relative in ("README.md", "README.zh-CN.md") and current_version:
            for match in VERSION_CLAIM_RE.finditer(text):
                value = match.group(1)
                line = line_number(text, match.start())
                if value == "0.0.7":
                    findings.append(
                        Finding(
                            relative,
                            line,
                            "version-mismatch",
                            f"README must not state VERSION {value} as current",
                        )
                    )
                elif value != current_version:
                    findings.append(
                        Finding(
                            relative,
                            line,
                            "version-mismatch",
                            f"README states VERSION {value}, VERSION file is {current_version}",
                        )
                    )

    unique = []
    seen = set()
    for finding in findings:
        if finding.key() in seen:
            continue
        seen.add(finding.key())
        unique.append(finding)
    return unique, checked, exempt


def write_fixture(path: Path, text: str) -> None:
    path.parent.mkdir(parents=True, exist_ok=True)
    path.write_text(text, encoding="utf-8")


def run_self_test() -> int:
    failures: list[str] = []
    long_text = "word " * (DEFAULT_MAX_WORDS + 10)

    def expect(name: str, condition: bool, detail: str = "") -> None:
        if not condition:
            failures.append(f"{name}: {detail}")

    with tempfile.TemporaryDirectory(prefix="doc-style-self-test-") as temporary:
        root = Path(temporary)
        write_fixture(root / "VERSION", "0.0.8\n")
        manifest = root / "manifest.txt"

        # A clean README passes, and code, tables, link list items, details,
        # and long link destinations do not count as prose paragraphs.
        good_readme = (
            "# Title\n\n"
            "`VERSION` is `0.0.8`.\n\n"
            "Short paragraph with [a long link](https://example.com/"
            + "segment/" * 60
            + ").\n\n"
            "```text\n"
            + long_text
            + "\n```\n\n"
            "| Column | Value |\n|---|---|\n| Cell | "
            + long_text
            + " |\n\n"
            "- ["
            + "label " * 130
            + "](https://example.com)\n\n"
            "<details>\n<summary>Raw</summary>\n\n"
            + long_text
            + "\n\n</details>\n"
        )
        write_fixture(root / "README.md", good_readme)
        manifest.write_text("README.md\n", encoding="utf-8")
        findings, checked, exempt = check_repository(root, manifest, DEFAULT_MAX_WORDS)
        expect("clean README has no findings", not findings, "; ".join(map(str, findings)))
        expect("clean README is checked", checked == 1 and exempt == 0, f"{checked}/{exempt}")

        # Long prose, long blockquote, long non-link list item, and long Chinese
        # prose are detected.
        bad_length = (
            "# Length\n\n"
            + long_text
            + "\n\n> "
            + "quote "
            + "word " * 130
            + "\n\n- "
            + "item " * 130
            + "\n\n"
            + "测" * 130
            + "\n"
        )
        write_fixture(root / "README.md", bad_length)
        findings, _, _ = check_repository(root, manifest, DEFAULT_MAX_WORDS)
        length_findings = [f for f in findings if f.rule == "paragraph-length"]
        kinds = " ".join(f.message for f in length_findings)
        expect("long prose is detected", len(length_findings) >= 4, kinds)
        expect("blockquote is checked", "quote paragraph" in kinds, kinds)
        expect("Chinese prose is counted", any("130 words" in m for m in [f.message for f in length_findings]), kinds)

        # Stale claims and a stale VERSION are detected.
        stale_readme = (
            "# Stale\n\n"
            "`VERSION` is `0.0.7` and v0.0.7 was published as a GitHub Release.\n\n"
            "The go 1.24+ badge covers the root module.\n\n"
            "The collector image is not published.\n\n"
            "| Component | State |\n|---|---|\n| Operator console | Beta |\n\n"
            "Historical inventory (2026-12-21): old table.\n\n"
            "Historical gap ledger (2026-12-21): old ledger.\n\n"
            "Historical branch, release, and build state (2026-12-17): old state.\n"
        )
        write_fixture(root / "README.md", stale_readme)
        findings, _, _ = check_repository(root, manifest, DEFAULT_MAX_WORDS)
        stale_messages = [f.message for f in findings if f.rule == "stale-claim"]
        expect("stale claims are detected", len(stale_messages) >= 6, "; ".join(stale_messages))
        expect(
            "stale VERSION is detected",
            any(f.rule == "version-mismatch" for f in findings),
            "; ".join(map(str, findings)),
        )
        expect(
            "go badge claim is detected",
            any("go-badge-covers" in m for m in stale_messages),
            "; ".join(stale_messages),
        )
        expect(
            "console beta row is detected",
            any("console-beta" in m for m in stale_messages),
            "; ".join(stale_messages),
        )

        # Chinese README stale claims are detected.
        chinese_readme = (
            "# 过期\n\n"
            "`VERSION` 为 `0.0.7`，v0.0.7 已发布。\n\n"
            "镜像未发布，操作台 Beta。\n\n"
            "历史清单（2026-12-21）：旧表。\n"
        )
        write_fixture(root / "README.zh-CN.md", chinese_readme)
        manifest.write_text("README.zh-CN.md\n", encoding="utf-8")
        findings, _, _ = check_repository(root, manifest, DEFAULT_MAX_WORDS)
        expect(
            "Chinese stale claims are detected",
            len([f for f in findings if f.rule == "stale-claim"]) >= 4,
            "; ".join(map(str, findings)),
        )

        # A VERSION claim that differs from the VERSION file is detected.
        write_fixture(root / "README.md", "# Version\n\n`VERSION` is `0.0.9`.\n")
        manifest.write_text("README.md\n", encoding="utf-8")
        findings, _, _ = check_repository(root, manifest, DEFAULT_MAX_WORDS)
        expect(
            "version mismatch is detected",
            any(f.rule == "version-mismatch" for f in findings),
            "; ".join(map(str, findings)),
        )

        # Historical, evidence, and archive paths are exempt even when listed.
        write_fixture(
            root / "docs/architecture/requirements-traceability-archive.md",
            "# Archive\n\n" + long_text + "\n\n`VERSION` is `0.0.7`.\n\nimage not published\n",
        )
        write_fixture(root / "CHANGELOG.md", "# Changelog\n\n" + long_text + "\n\nv0.0.7 was published.\n")
        write_fixture(root / "README.md", "# Good\n\nShort paragraph. `VERSION` is `0.0.8`.\n")
        manifest.write_text(
            "README.md\n"
            "docs/architecture/requirements-traceability-archive.md\n"
            "CHANGELOG.md\n",
            encoding="utf-8",
        )
        findings, checked, exempt = check_repository(root, manifest, DEFAULT_MAX_WORDS)
        expect("exempt history has no findings", not findings, "; ".join(map(str, findings)))
        expect("exempt history is skipped", checked == 1 and exempt == 2, f"{checked}/{exempt}")

    if failures:
        for failure in failures:
            print(f"doc-style self-test: {failure}", file=sys.stderr)
        return 1
    print("doc-style self-test: passed")
    return 0


def main(argv=None) -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument(
        "--manifest",
        default=None,
        help="active document manifest (default: hack/doc-style-files.txt)",
    )
    parser.add_argument(
        "--max-words",
        type=int,
        default=DEFAULT_MAX_WORDS,
        help=f"paragraph word limit (default: {DEFAULT_MAX_WORDS})",
    )
    parser.add_argument(
        "--self-test",
        action="store_true",
        help="run built-in fixture checks against temporary files",
    )
    args = parser.parse_args(argv)

    if args.self_test:
        return run_self_test()

    root = Path(__file__).resolve().parent.parent
    manifest = Path(args.manifest) if args.manifest else root / "hack" / "doc-style-files.txt"
    if not manifest.is_file():
        print(f"doc-style: manifest not found: {manifest}", file=sys.stderr)
        return 2

    findings, checked, exempt = check_repository(root, manifest, args.max_words)
    for finding in findings:
        print(finding, file=sys.stderr)
    if findings:
        print(
            f"doc-style: {len(findings)} violation(s) across {checked} active file(s)",
            file=sys.stderr,
        )
        return 1
    print(f"doc-style: {checked} active file(s) checked, {exempt} historical file(s) exempt")
    return 0


if __name__ == "__main__":
    sys.exit(main())
