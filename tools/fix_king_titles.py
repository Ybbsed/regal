#!/usr/bin/env python3
"""
Bereinigt Titel wie '2016 - End of Watch; Bill Hodges...' oder
'2006 - Cell (read by Campbell Scott)' ueber Regals API (Overrides).
Originaldateien, Ordner und Hoer-Positionen bleiben komplett unberuehrt.

Start (Regal muss laufen):
    python fix_king_titles.py            # Vorschau (aendert noch nichts)
    python fix_king_titles.py --apply    # Aenderungen in Regal speichern
"""
import argparse
import json
import re
import sys
import urllib.request

API = "http://localhost:8765"

NOISE_PAREN = re.compile(
    r"\s*[\(\[]\s*(?:"
    r"read\s+by|narrated\s+by|performed\s+by|unabridged|abridged|"
    r"dt\s*\d+|dark\s+tower|with\s+|the\s+shining|\d+\s+(?:short|novella|stor)"
    r")[^)\]]*[\)\]]?",
    re.I,
)


def clean_title(raw: str):
    t = raw.strip()
    series, idx = None, None

    # 1. Fuehrende Jahreszahl: "2016 - ", "1997 – "
    t = re.sub(r"^(?:19|20)\d{2}\s*[-–—]\s*", "", t)

    # 2. Fuehrender Autor-Prefix
    t = re.sub(r"^(?:Stephen\s+King|Richard\s+Bachman|Various\s+Authors)\s*[-–—]\s*", "", t, flags=re.I)

    # 3. Dark-Tower-Kuerzel aus Klammer retten: "(DT4 - read by ...)"
    m_dt = re.search(r"\((?:DT|Dark\s+Tower)\s*#?(\d+(?:\.\d+)?)[^)]*\)", t, flags=re.I)
    if m_dt:
        series, idx = "The Dark Tower", m_dt.group(1)

    # 4. Semikolon-Anhang (z. B. "; Bill Hodges Trilogy 1")
    m_semi = re.search(r";\s*(.+)$", t)
    if m_semi:
        after = m_semi.group(1).strip()
        if re.search(r"bill\s+hodges", after, flags=re.I):
            series = "Bill Hodges Trilogy"
            m_num = re.search(r"(\d+)", after)
            if m_num:
                idx = m_num.group(1)
        t = t[: m_semi.start()].strip()

    # 5. Klammer-Zusatz & lose Endungen entfernen
    t = NOISE_PAREN.sub("", t)
    t = re.sub(r"\s*[-–—,:]?\s*(?:unabridged|abridged)\b.*$", "", t, flags=re.I)
    t = re.sub(r"\s*[-–—,:]?\s*(?:read|narrated)\s+by\b.*$", "", t, flags=re.I)

    # 6. "11 22 63" -> "11/22/63"
    if re.fullmatch(r"11[\s._-]+22[\s._-]+63", t):
        t = "11/22/63"

    t = re.sub(r"\s{2,}", " ", t).strip(" -–—,:;")
    return t, series, idx


def api_get(path: str):
    with urllib.request.urlopen(API + path, timeout=15) as r:
        return json.loads(r.read().decode("utf-8"))


def api_post_json(path: str, payload: dict):
    data = json.dumps(payload).encode("utf-8")
    req = urllib.request.Request(
        API + path, data=data, method="POST", headers={"Content-Type": "application/json"}
    )
    with urllib.request.urlopen(req, timeout=15) as r:
        return r.status


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--apply", action="store_true", help="Aenderungen wirklich an Regal senden")
    ap.add_argument("--author", default="king", help="Autor-Filter (Teilstring, Standard: king; 'all' fuer alle)")
    args = ap.parse_args()

    try:
        books = api_get("/api/state").get("books", [])
    except Exception as e:
        sys.exit(f"Regal nicht erreichbar unter {API} ({e}). Laeuft Regal.exe?")

    author_q = args.author.strip().lower()
    changes = []

    for b in books:
        author = (b.get("author") or "").strip()
        if author_q != "all" and author_q not in author.lower():
            continue

        old_title = b.get("title") or ""
        new_title, ser, idx = clean_title(old_title)
        patch = {}
        if new_title and new_title != old_title:
            patch["title"] = new_title
        if ser and not b.get("series"):
            patch["series"] = ser
            if idx:
                patch["seriesIndex"] = idx
        if author.lower() == "king":
            patch["author"] = "Stephen King"

        if patch:
            changes.append((b, patch))

    if not changes:
        print("Keine bereinigbaren Titel gefunden.")
        return

    print(f"{len(changes)} Titel gefunden:\n")
    for b, patch in changes:
        kind = "AUDIO" if b.get("audio") else "EBOOK"
        new_t = patch.get("title", b["title"])
        extra = ""
        if "series" in patch:
            extra += f"  [Serie: {patch['series']} #{patch.get('seriesIndex', '?')}]"
        if "author" in patch:
            extra += f"  [Autor: {patch['author']}]"
        print(f"  [{kind}] {b['title']}\n       -> {new_t}{extra}")

    if not args.apply:
        print("\nVorschau (Dry-Run) – nichts geaendert. Zum Uebernehmen:")
        print("  python fix_king_titles.py --apply")
        return

    ok = 0
    for b, patch in changes:
        api_post_json(f"/api/meta/{b['id']}", patch)
        ok += 1
    print(f"\nFertig: {ok} Titel aktualisiert. Seite in Regal neu laden (F5).")


if __name__ == "__main__":
    main()