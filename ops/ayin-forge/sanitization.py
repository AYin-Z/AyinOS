"""Match sensitive text without including matched values in diagnostics."""

from __future__ import annotations

import ipaddress
import re
from typing import Iterator


IP_RE = re.compile(r"(?<![\w.])(?:\d{1,3}\.){3}\d{1,3}(?![\w.])")
TOKEN_RE = re.compile(r"sk-[A-Za-z0-9]{20,}|ghp_[A-Za-z0-9]{20,}|AKIA[0-9A-Z]{16}|cli_[a-f0-9]{16,}|BEGIN [A-Z ]+ PRIVATE KEY|(?:sk-|ghp_)[A-Za-z0-9]{6,19}\.\.\.")
ASSIGNMENT_RE = re.compile(r"""(?i)\b(?:api[_-]?key|access[_-]?token|password|secret)\s*[:=]\s*["'][A-Za-z0-9_./+=\-]{20,}["']""")



def sensitive_matches(text: str) -> Iterator[tuple[int, int, str]]:
    for pattern in (TOKEN_RE, ASSIGNMENT_RE):
        for match in pattern.finditer(text):
            yield match.start(), match.end(), "credential pattern"
    for match in IP_RE.finditer(text):
        try:
            public = ipaddress.ip_address(match.group()).is_global
        except ValueError:
            continue
        if public:
            yield match.start(), match.end(), "public IP"


def redact_trace(text: str) -> str:
    spans = sorted(sensitive_matches(text))
    if not spans:
        return text
    chunks: list[str] = []
    cursor = 0
    for start, end, _ in spans:
        if start >= cursor:
            chunks.extend((text[cursor:start], "[redacted]"))
        cursor = max(cursor, end)
    chunks.append(text[cursor:])
    return "".join(chunks)
