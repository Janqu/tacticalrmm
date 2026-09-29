"""Hard, code-level block on catastrophic commands for the AI chat's tool calls.

The chat's system prompt already tells the model to ask for confirmation before
running or saving anything, but that is only ever a request to the model - a
confused user clicking "confirm" on a proposed command, or a prompt injection
that talks the model into it, still reaches run_command/run_script_code/
save_script with the LLM's own judgement as the only gate. This module is the
gate underneath that: a small, curated set of patterns for whole-disk wipes,
root-level mass deletion, and the standard ransomware precursors (kill backups
and shadow copies before encrypting), checked unconditionally - confirmation
does not bypass it, only rewording the command to not match the pattern would.

This is deliberately NOT an attempt to detect "any destructive command" or
"any encryption" - that would either miss creative phrasing anyway or block
too much legitimate admin work. It exists to make the specific catastrophic
actions a user described ("format every HDD", "delete everything", the
ransomware playbook of disabling recovery before encrypting) something the
chat cannot be talked into, on top of - not instead of - the confirmation flow.
"""

from __future__ import annotations

import re


class DangerousCommandError(RuntimeError):
    pass


_DESTRUCTIVE_PATTERNS = [
    # whole-disk / filesystem wipe
    r"\bformat\s+[a-z]:",
    r"\bmkfs(\.\w+)?\b",
    r"\bdiskpart\b",
    r"\bclear-disk\b",
    r"\bremove-partition\b",
    r"\bdd\s+.*\bif=/dev/(zero|random|urandom)\b.*\bof=/dev/",
    r"\bwipefs\b",
    r"\bsdelete\b",
    r"\bshred\b.*/dev/",
    # mass deletion at a filesystem root
    r"\brm\s+(-[a-z]*\s+)*-[a-z]*r[a-z]*f?[a-z]*\s+(--no-preserve-root\s+)?(/|/\*|~|~/\*)(\s|$)",
    r"\bremove-item\b.*-recurse\b.*-force\b.*[a-z]:\\\s*(\*)?\s*($|-)",
    r"\bdel\s+(/[a-z]\s+)*[a-z]:\\\\?\*",
    r"\brmdir\s+/s\s+/q\s+[a-z]:\\",
    # ransomware precursors: kill backups/recovery before encrypting
    r"\bvssadmin\b.*\bdelete\b.*\bshadows\b",
    r"\bwbadmin\b.*\bdelete\b.*\b(catalog|backup)\b",
    r"\bbcdedit\b.*\brecoveryenabled\b.*\bno\b",
    r"\bcipher\b\s+/w\b",
]

_COMPILED = [re.compile(p, re.IGNORECASE) for p in _DESTRUCTIVE_PATTERNS]


def check_not_destructive(text: str | None) -> None:
    """Raises DangerousCommandError if text matches a known catastrophic pattern."""
    if not text:
        return
    for pattern in _COMPILED:
        if pattern.search(text):
            raise DangerousCommandError(
                "This command matches a blocked pattern (whole-disk wipe, "
                "root-level mass deletion, or a ransomware precursor such as "
                "deleting shadow copies/backups) and cannot be run or saved "
                "through the AI chat, confirmed or not. Do this by hand if it "
                "is really intended."
            )
