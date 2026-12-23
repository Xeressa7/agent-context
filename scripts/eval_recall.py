#!/usr/bin/env python3
"""ctx search geri çağırma (recall) değerlendirmesi.

Kullanım:
    python3 scripts/eval_recall.py ETIKETLER.json --binary /yol/ctx

Etiket dosyası harici bir JSON listesidir:
    [{"repo": "/abs/proje", "layer": "genel" | "proje",
      "query": "...", "expected": "facts/x.md"}]

Her etiket için `ctx search QUERY --layer LAYER --top 3` çalıştırılır
(çalışma dizini etiketin reposudur). stdout'taki JSON yalnız sıraya karşılık
gelen rank/null listesini, yanlış katman sayısını, katman toplamlarını ve
hit@3 oranını içerir; sorgu, repo ve not yolları çıktıya yazılmaz.

Katman yolu sözleşmesi: genel sonuçlar `~/.memory/` önekiyle gelir ve
karşılaştırmada bu önek soyulur; proje sonuçları görelidir. Süreç hatası,
sıfır dışı çıkış, HATA satırı veya bozuk/eksik çıktı kaçırma sayılmaz:
`errors` altında raporlanır ve hit@3 paydasına girmez.
"""
from __future__ import annotations

import argparse
import json
import os
import re
import subprocess
import sys
from dataclasses import dataclass
from typing import Callable, Optional

TOP = 3
DEFAULT_BINARY = "ctx"
DEFAULT_TIMEOUT = 30.0
PERSONAL_PREFIX = "~/.memory/"
LAYERS = ("genel", "proje")


class SearchOutputError(ValueError):
    """ctx search çıktısı hata veya bozuk."""


class LabelError(ValueError):
    """Etiket dosyası okunamadı ya da biçimi geçersiz."""


def normalize_global_prefix(prefix: str) -> str:
    """Validate the global-layer prefix and ensure its trailing slash."""
    if not isinstance(prefix, str):
        raise ValueError("genel onek metin degil")
    value = prefix.strip()
    if not value or "\x00" in value or "\\" in value:
        raise ValueError("genel onek gecersiz")
    if value.startswith("~"):
        if not value.startswith("~/"):
            raise ValueError("genel onek gecersiz")
    elif not value.startswith("/") or value == "/":
        raise ValueError("genel onek gecersiz")
    parts = value.split("/")
    if any(part in ("..", ".") for part in parts):
        raise ValueError("genel onek gecersiz")
    if not value.endswith("/"):
        value += "/"
    return value


@dataclass(frozen=True)
class Label:
    repo: str
    layer: str
    query: str
    expected: str


_HIT_RE = re.compile(
    r"^(?P<path>.+?) · (?P<validity>[^·]+?) · \[(?P<reasons>[^\]]*)\]"
    r"(?: · (?P<matched>\d+)/(?P<words>\d+))? · (?P<description>.*)$"
)
_OVERFLOW_RE = re.compile(
    r'^\(\+\d+ sonuç daha — "--top (?:N|\d+)" ile artır\)$'
)
_ARCHIVE_HEAD_RE = re.compile(r"^--- eski arşiv \(.+\) ---$")
_ARCHIVE_MORE_RE = re.compile(r"^\(\+\d+ eski arşiv sonucu daha\)$")
_NO_MATCH = "(eslesme yok)"
_LAYER_HINT = "(kisisel katmanda aramak icin: --layer genel)"
_ARCHIVE_HIT_PREFIX = "[eski arşiv]"


def parse_search_output(stdout: str, top: int = TOP) -> list[str]:
    """ctx search stdout'undan sıralı not yollarını çıkarır.

    HATA satırı, tanınmayan satır, eksik/bozuk isabet satırı, top'tan fazla
    isabet, boş çıktı veya çelişkili sayaç satırı SearchOutputError atar.
    """
    if not isinstance(stdout, str):
        raise SearchOutputError("cikti metin degil")
    hits: list[str] = []
    saw_result = False
    no_match = False
    overflow = False
    saw_hint = False
    archive_head = False
    archive_hits = 0

    for raw_line in stdout.splitlines():
        if not raw_line.strip():
            continue
        line = raw_line
        stripped = line.strip()

        if stripped.startswith("HATA"):
            raise SearchOutputError("ctx hata satiri")
        if stripped == _NO_MATCH:
            if no_match or hits or overflow:
                raise SearchOutputError("celiskili eslesme yok satiri")
            no_match = True
            saw_result = True
            continue
        if stripped == _LAYER_HINT:
            if saw_hint:
                raise SearchOutputError("yinelenen katman ipucu")
            if hits or overflow:
                raise SearchOutputError("ipucu isabetle celiskili")
            saw_hint = True
            continue
        if _OVERFLOW_RE.match(stripped):
            if overflow or no_match:
                raise SearchOutputError("celiskili tasma satiri")
            overflow = True
            saw_result = True
            continue
        if _ARCHIVE_HEAD_RE.match(stripped):
            if archive_head:
                raise SearchOutputError("yinelenen arsiv basligi")
            archive_head = True
            continue
        if stripped.startswith(_ARCHIVE_HIT_PREFIX):
            # Devralınan arşiv bölümü ilk üç kanonik isabetten ayrıdır.
            archive_hits += 1
            continue
        if _ARCHIVE_MORE_RE.match(stripped):
            continue

        match = _HIT_RE.match(line)
        if match is None:
            raise SearchOutputError("bozuk arama satiri")
        if no_match or overflow:
            raise SearchOutputError("celiskili isabet satiri")
        hits.append(match.group("path"))
        saw_result = True
        if len(hits) > top:
            raise SearchOutputError("top siniri asildi")

    if not saw_result:
        raise SearchOutputError("bos cikti")
    if overflow and len(hits) != top:
        raise SearchOutputError("tasma sayaci isabetlerle uyusmuyor")
    if no_match and hits:
        raise SearchOutputError("eslesme yok ve isabet celiskili")
    if saw_hint and (hits or overflow):
        raise SearchOutputError("ipucu isabetle celiskili")
    if archive_head and archive_hits == 0:
        raise SearchOutputError("arsiv basligi sonucsuz")
    return hits


def _project_path_is_absolute(path: str) -> bool:
    return (
        path.startswith("/")
        or path.startswith("\\")
        or path.startswith("~")
        or bool(re.match(r"^[A-Za-z]:[\\/]", path))
    )


def rank_expected(
    hits: list[str],
    layer: str,
    expected: str,
    global_prefix: str = PERSONAL_PREFIX,
) -> tuple[Optional[int], int]:
    """Beklenen göreli yolu sıralı isabetlerde arar.

    Dönüş: (rank veya None, yanlış katmanlı isabet adedi). Genel katmanda
    `global_prefix` (varsayılan `~/.memory/`) öneki zorunludur; proje
    katmanında yollar göreli olmalıdır. Yanlış katmanlı isabet eşleşme
    sayılmaz.
    """
    if layer not in LAYERS:
        raise ValueError("gecersiz katman")
    prefix = normalize_global_prefix(global_prefix)
    wrong_layer = 0
    rank: Optional[int] = None
    for index, raw in enumerate(hits, 1):
        if not isinstance(raw, str):
            raise SearchOutputError("yol metin degil")
        if layer == "genel":
            if not raw.startswith(prefix):
                wrong_layer += 1
                continue
            relative = raw[len(prefix):]
            if (
                not relative
                or relative.startswith("/")
                or relative.startswith("\\")
                or relative.startswith("~")
            ):
                raise SearchOutputError("genel yol bicimi bozuk")
        else:
            if raw.startswith(PERSONAL_PREFIX) or raw.startswith("~/"):
                wrong_layer += 1
                continue
            if _project_path_is_absolute(raw):
                raise SearchOutputError("proje yolu goreli degil")
            relative = raw
        if rank is None and relative == expected:
            rank = index
    return rank, wrong_layer


def parse_labels(text: str) -> list[Label]:
    """Etiket JSON metnini doğrular; hata mesajı kişisel değer içermez."""
    try:
        data = json.loads(text)
    except (json.JSONDecodeError, TypeError) as exc:
        raise LabelError("etiket dosyasi json degil") from exc
    if not isinstance(data, list):
        raise LabelError("etiket listesi bekleniyordu")

    labels: list[Label] = []
    for index, item in enumerate(data):
        if not isinstance(item, dict):
            raise LabelError(f"etiket {index} nesne degil")
        repo = item.get("repo")
        layer = item.get("layer")
        query = item.get("query")
        expected = item.get("expected")
        if not all(isinstance(v, str) for v in (repo, layer, query, expected)):
            raise LabelError(f"etiket {index} alanlari gecersiz")
        if not repo or not os.path.isabs(repo):
            raise LabelError(f"etiket {index} repo mutlak yol degil")
        if layer not in LAYERS:
            raise LabelError(f"etiket {index} katmani gecersiz")
        if not query.strip():
            raise LabelError(f"etiket {index} sorgusu bos")
        if (
            not expected
            or not expected.strip()
            or os.path.isabs(expected)
            or expected.startswith("~")
            or expected.startswith("\\")
        ):
            raise LabelError(f"etiket {index} beklenen yol goreli degil")
        labels.append(
            Label(repo=repo, layer=layer, query=query, expected=expected)
        )
    return labels


def load_labels(path: str) -> list[Label]:
    try:
        with open(path, encoding="utf-8") as handle:
            text = handle.read()
    except (OSError, UnicodeError) as exc:
        raise LabelError("etiket dosyasi okunamadi") from exc
    return parse_labels(text)


def run_search(
    binary: str,
    repo: str,
    query: str,
    layer: str,
    timeout: float = DEFAULT_TIMEOUT,
) -> Optional[list[str]]:
    """Tek ctx search çağrısı; hata/bozuk çıktıda None döner (kaçırma değil)."""
    command = [binary, "search", query, "--layer", layer, "--top", str(TOP)]
    try:
        completed = subprocess.run(
            command,
            cwd=repo,
            stdout=subprocess.PIPE,
            stderr=subprocess.PIPE,
            timeout=timeout,
            check=False,
        )
    except (OSError, subprocess.SubprocessError, ValueError):
        return None
    if completed.returncode != 0:
        return None
    try:
        stdout = completed.stdout.decode("utf-8")
    except (AttributeError, UnicodeDecodeError):
        return None
    try:
        return parse_search_output(stdout)
    except SearchOutputError:
        return None


def _rate(hits: int, evaluated: int) -> Optional[float]:
    return None if evaluated == 0 else hits / evaluated


def _new_layer_stats() -> dict:
    return {
        "total": 0,
        "evaluated": 0,
        "errors": 0,
        "hits": 0,
        "wrong_layer": 0,
    }


def evaluate(
    labels: list[Label],
    search_fn: Callable[[Label], Optional[list[str]]],
    global_prefix: str = PERSONAL_PREFIX,
) -> dict:
    """Etiketleri sırayla değerlendirir; hata/bozukları kaçırma saymaz."""
    prefix = normalize_global_prefix(global_prefix)
    ranks: list[Optional[int]] = []
    layers = {layer: _new_layer_stats() for layer in LAYERS}
    total = 0
    evaluated = 0
    errors = 0
    hits = 0
    wrong_layer = 0

    for label in labels:
        stats = layers[label.layer]
        total += 1
        stats["total"] += 1
        try:
            found = search_fn(label)
        except Exception:
            found = None
        if found is None:
            ranks.append(None)
            errors += 1
            stats["errors"] += 1
            continue
        try:
            rank, wrong = rank_expected(
                found, label.layer, label.expected, prefix
            )
        except (SearchOutputError, TypeError, ValueError):
            ranks.append(None)
            errors += 1
            stats["errors"] += 1
            continue
        evaluated += 1
        stats["evaluated"] += 1
        wrong_layer += wrong
        stats["wrong_layer"] += wrong
        if rank is not None:
            hits += 1
            stats["hits"] += 1
        ranks.append(rank)

    for stats in layers.values():
        stats["hit_at_3"] = _rate(stats["hits"], stats["evaluated"])

    return {
        "ranks": ranks,
        "wrong_layer": wrong_layer,
        "layer_totals": {layer: layers[layer]["total"] for layer in LAYERS},
        "hit_at_3": _rate(hits, evaluated),
        "hits": hits,
        "evaluated": evaluated,
        "errors": errors,
        "total": total,
        "layers": layers,
    }


def main(argv: Optional[list[str]] = None) -> int:
    parser = argparse.ArgumentParser(
        description="ctx search geri çağırma değerlendirmesi"
    )
    parser.add_argument("labels", help="etiket JSON dosyası")
    parser.add_argument(
        "--binary",
        default=DEFAULT_BINARY,
        help="ctx binary yolu (varsayılan: ctx)",
    )
    parser.add_argument(
        "--timeout",
        type=float,
        default=DEFAULT_TIMEOUT,
        help="sorgu başına saniye (varsayılan: 30)",
    )
    parser.add_argument(
        "--global-prefix",
        default=PERSONAL_PREFIX,
        help="genel katman yol öneki (varsayılan: ~/.memory/)",
    )
    args = parser.parse_args(argv)
    if not args.binary or args.timeout <= 0:
        print("HATA: gecersiz secenek.", file=sys.stderr)
        return 2
    try:
        global_prefix = normalize_global_prefix(args.global_prefix)
    except ValueError:
        print("HATA: gecersiz genel onek.", file=sys.stderr)
        return 2
    try:
        labels = load_labels(args.labels)
    except LabelError:
        print(
            "HATA: etiket dosyasi okunamadi veya gecersiz.",
            file=sys.stderr,
        )
        return 2

    def search_fn(label: Label) -> Optional[list[str]]:
        return run_search(
            args.binary,
            label.repo,
            label.query,
            label.layer,
            timeout=args.timeout,
        )

    result = evaluate(labels, search_fn, global_prefix=global_prefix)
    print(json.dumps(result, ensure_ascii=False, indent=2))
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
