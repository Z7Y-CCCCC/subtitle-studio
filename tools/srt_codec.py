"""Read the integer-millisecond SRT cues used by the desktop worker."""

from dataclasses import dataclass
from pathlib import Path
import re


_STAMP = r"(\d+):([0-5]\d):([0-5]\d)[,.](\d{3})"
_RANGE = re.compile(r"^\s*" + _STAMP + r"\s*-->\s*" + _STAMP + r"(?:\s+.*)?$")


@dataclass(slots=True)
class Cue:
    start: int
    end: int
    text: str


def _milliseconds(parts):
    h, m, s, ms = map(int, parts)
    return ((h * 60 + m) * 60 + s) * 1000 + ms


def read_srt(path):
    result = []
    data = Path(path).read_text(encoding='utf-8-sig').strip()
    for block in re.split(r"\n[ \t]*\n+", data):
        lines = block.splitlines()
        for i in range(min(2, len(lines))):
            match = _RANGE.fullmatch(lines[i])
            if not match:
                continue
            start, end = _milliseconds(match.groups()[:4]), _milliseconds(match.groups()[4:])
            text = '\n'.join(lines[i+1:]).strip()
            if end > start:
                result.append(Cue(start, end, text))
            break
    return result


def stamp(value):
    seconds, ms = divmod(value, 1000)
    minutes, s = divmod(seconds, 60)
    h, m = divmod(minutes, 60)
    return f'{h:02}:{m:02}:{s:02},{ms:03}'
