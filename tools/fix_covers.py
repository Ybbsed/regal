#!/usr/bin/env python3
"""
Ersetzt graue/fehlende oder gezielt gefilterte Cover in Regal direkt ueber die API.
Quellen: Google Books -> Apple Books / iTunes (mit Rate-Limit-Backoff) -> Open Library.

Beispiele (Regal.exe muss laufen):
    python fix_covers.py --filter "Rad der Zeit" --force --country de
    python fix_covers.py --filter "Rad der Zeit" --force --country de --apply
    python fix_covers.py --filter "Jordan" --force --country de --apply
    python fix_covers.py --grayscale --country de --apply
"""
import argparse
import io
import json
import re
import sys
import time
import urllib.error
import urllib.parse
import urllib.request

try:
    from PIL import Image
except ImportError:
    Image = None

API = "http://localhost:8765"
UA = {"User-Agent": "RegalCoverFetcher/2.0"}


def fetch_bytes(url: str, timeout: int = 18, retries: int = 3) -> bytes:
    for attempt in range(retries):
        req = urllib.request.Request(url, headers=UA)
        try:
            with urllib.request.urlopen(req, timeout=timeout) as r:
                return r.read()
        except urllib.error.HTTPError as e:
            if e.code in (403, 429, 503) and attempt + 1 < retries:
                wait = 4 * (attempt + 1)
                print(f"      [Rate-Limit HTTP {e.code}] warte {wait}s ...")
                time.sleep(wait)
                continue
            raise


def fetch_json(url: str, timeout: int = 18) -> dict:
    return json.loads(fetch_bytes(url, timeout=timeout).decode("utf-8"))


def is_grayscale_image(data: bytes, strict: bool = False) -> bool:
    """Erkennt Graustufen-Cover (auch leicht getoente/sepia oder mit kleinem buntem Logo)."""
    if Image is None:
        sys.exit("Fuer --grayscale bitte einmal 'pip install pillow' ausfuehren.")
    try:
        im = Image.open(io.BytesIO(data)).convert("RGB").resize((64, 64))
    except Exception:
        return False
    pixels = list(im.getdata())
    chromas = [max(r, g, b) - min(r, g, b) for r, g, b in pixels]
    avg_chroma = sum(chromas) / len(chromas)
    colorful = sum(1 for c in chromas if c > 28) / len(chromas)
    if strict:
        # Fuer heruntergeladene Treffer: nur wirklich reine Graustufen ablehnen
        return avg_chroma < 6.0 and colorful < 0.02
    # Fuer bestehende Cover: auch leicht getoente / fast-graue Cover erfassen
    return avg_chroma < 14.0 and colorful < 0.08


def norm_words(s: str) -> set:
    s = re.sub(r"[^a-z0-9äöüß]+", " ", s.lower())
    stop = {"the", "der", "die", "das", "ein", "eine", "und", "and", "von", "des", "dem", "den", "band", "teil", "buch", "vol"}
    return {w for w in s.split() if len(w) > 1 and w not in stop}


def author_surnames(author: str) -> list:
    parts = re.split(r"[,;&/]+|\bund\b|\band\b", author, flags=re.I)
    names = []
    for p in parts:
        toks = [t for t in re.sub(r"[^a-zäöüß\s-]", " ", p.lower()).split() if len(t) > 1]
        if toks:
            names.append(toks[-1])
    return names


def title_variants(title: str, series: str = "") -> list:
    """Erzeugt saubere Suchvarianten (z. B. ohne 'Das Rad der Zeit 01 - ' oder '(Band 3)')."""
    t = title.strip()
    variants = [t]

    t2 = re.sub(r"\s*[\(\[][^)\]]*[\)\]]", "", t).strip()
    t2 = re.sub(r"^(?:band|teil|buch|vol\.?)\s*\d+\s*[-–—:.]?\s*", "", t2, flags=re.I).strip()
    t2 = re.sub(r"^\d{1,2}\s*[-–—:.]\s*", "", t2).strip()
    if t2 and t2 not in variants:
        variants.append(t2)

    m = re.match(r"^(?:das\s+)?rad\s+der\s+zeit(?:\s*(?:band|teil|buch)?\s*\d+)?\s*[-–—:,]+\s*(.+)$", t2, flags=re.I)
    if m:
        sub = m.group(1).strip()
        if sub and sub not in variants:
            variants.insert(0, sub)
    elif series:
        esc = re.escape(series.strip())
        m2 = re.match(rf"^{esc}(?:\s*(?:band|teil|buch|#)?\s*\d+)?\s*[-–—:,]+\s*(.+)$", t2, flags=re.I)
        if m2:
            sub = m2.group(1).strip()
            if sub and sub not in variants:
                variants.insert(0, sub)

    for sep in (" - ", " – ", ": "):
        if sep in t2:
            left, right = [x.strip() for x in t2.split(sep, 1)]
            for cand in (right, left):
                if len(cand) >= 4 and cand not in variants:
                    variants.append(cand)

    return variants


def score_match(query_title: str, surnames: list, res_title: str, res_author: str) -> int:
    q_words = norm_words(query_title)
    r_words = norm_words(res_title)
    overlap = len(q_words & r_words)
    if q_words and overlap == 0:
        return 0
    score = overlap * 4
    if q_words and q_words.issubset(r_words):
        score += 4
    ra = res_author.lower()
    if any(sn in ra for sn in surnames):
        score += 6
    elif surnames:
        score -= 2
    return score


def search_itunes(title: str, author: str, is_audio: bool, country: str):
    media = "audiobook" if is_audio else "ebook"
    surnames = author_surnames(author)
    short_author = surnames[0] if surnames else author
    q = urllib.parse.urlencode({"term": f"{title} {short_author}".strip(), "media": media, "country": country, "limit": 8})
    try:
        results = fetch_json(f"https://itunes.apple.com/search?{q}").get("results", [])
    except Exception as e:
        print(f"      [iTunes-{country} Fehler: {e}]")
        return None, None

    best = (0, None, None)
    for item in results:
        art = item.get("artworkUrl100") or item.get("artworkUrl60")
        if not art:
            continue
        rt = item.get("trackName") or item.get("collectionName") or ""
        ra = item.get("artistName") or ""
        sc = score_match(title, surnames, rt, ra)
        if sc > best[0]:
            hi = re.sub(r"\d+x\d+bb", "1000x1000bb", art)
            best = (sc, hi, f"Apple Books ({country}): {rt} — {ra}")
    return (best[1], best[2]) if best[0] >= 4 else (None, None)


def search_google_books(title: str, author: str, lang: str):
    surnames = author_surnames(author)
    q_parts = [f'intitle:"{title}"']
    if surnames:
        q_parts.append(f"inauthor:{surnames[0]}")
    params = {"q": " ".join(q_parts), "maxResults": 8, "printType": "books"}
    if lang:
        params["langRestrict"] = lang
    try:
        items = fetch_json("https://www.googleapis.com/books/v1/volumes?" + urllib.parse.urlencode(params)).get("items", [])
    except Exception as e:
        print(f"      [GoogleBooks Fehler: {e}]")
        return None, None

    best = (0, None, None)
    for item in items:
        vi = item.get("volumeInfo") or {}
        links = vi.get("imageLinks") or {}
        img_url = links.get("extraLarge") or links.get("large") or links.get("medium") or links.get("thumbnail")
        if not img_url:
            continue
        rt = vi.get("title") or ""
        if vi.get("subtitle"):
            rt = f"{rt} {vi['subtitle']}"
        ra = ", ".join(vi.get("authors") or [])
        sc = score_match(title, surnames, rt, ra)
        if sc > best[0]:
            img_url = img_url.replace("http://", "https://").replace("&edge=curl", "")
            img_url = re.sub(r"zoom=\d", "zoom=2", img_url)
            best = (sc, img_url, f"Google Books: {rt} — {ra}")
    return (best[1], best[2]) if best[0] >= 4 else (None, None)


def search_openlibrary(title: str, author: str):
    surnames = author_surnames(author)
    params = {"title": title, "limit": 6}
    if surnames:
        params["author"] = surnames[0]
    try:
        docs = fetch_json("https://openlibrary.org/search.json?" + urllib.parse.urlencode(params)).get("docs", [])
    except Exception:
        return None, None
    for d in docs:
        cid = d.get("cover_i")
        if cid:
            return f"https://covers.openlibrary.org/b/id/{cid}-L.jpg?default=false", f"OpenLibrary: {d.get('title', '')}"
    return None, None


def find_cover(b: dict, country: str, delay: float):
    raw_title = (b.get("title") or "").strip()
    author = (b.get("author") or "").strip()
    series = (b.get("series") or "").strip()
    is_audio = bool(b.get("audio"))
    variants = title_variants(raw_title, series)
    lang = "de" if country == "de" else "en"

    # 1. Google Books zuerst (stark bei deutschen Ausgaben, entspannteres Rate-Limit)
    for vt in variants[:2]:
        url, label = search_google_books(vt, author, lang)
        if url:
            return url, label
        time.sleep(delay * 0.5)

    # 2. Apple Books / iTunes
    for vt in variants[:2]:
        url, label = search_itunes(vt, author, is_audio, country)
        if url:
            return url, label
        time.sleep(delay)

    # 3. Fallback anderer Store + Open Library
    other = "us" if country != "us" else "de"
    url, label = search_itunes(variants[0], author, is_audio, other)
    if url:
        return url, label
    return search_openlibrary(variants[0], author)


def upload_cover(book_id: str, img_bytes: bytes):
    req = urllib.request.Request(f"{API}/api/cover/{book_id}", data=img_bytes, method="POST")
    with urllib.request.urlopen(req, timeout=20) as r:
        return r.status


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--grayscale", action="store_true", help="Graue/fast-graue Cover erkennen")
    ap.add_argument("--missing", action="store_true", help="Buecher ohne Cover einschliessen")
    ap.add_argument("--filter", default="", help="Filter auf Titel, Autor oder Serie (z. B. 'Rad der Zeit' oder 'Jordan')")
    ap.add_argument("--force", action="store_true", help="In Kombination mit --filter alle Treffer ersetzen (auch ohne Graustufen-Check)")
    ap.add_argument("--ebooks-only", action="store_true", help="Nur E-Books bearbeiten")
    ap.add_argument("--audio-only", action="store_true", help="Nur Hoerbuecher bearbeiten")
    ap.add_argument("--country", default="de", help="Store/Sprache (de oder us, Standard: de)")
    ap.add_argument("--delay", type=float, default=1.2, help="Pause zwischen Anfragen in Sekunden (Standard: 1.2)")
    ap.add_argument("--apply", action="store_true", help="Neue Cover wirklich in Regal hochladen")
    args = ap.parse_args()

    if not args.grayscale and not args.missing and not args.filter:
        sys.exit("Bitte mindestens --grayscale, --missing oder --filter angeben.")

    try:
        books = fetch_json(f"{API}/api/state").get("books", [])
    except Exception as e:
        sys.exit(f"Regal nicht erreichbar unter {API} ({e}). Laeuft Regal.exe?")

    q = args.filter.strip().lower()
    candidates = []
    for b in books:
        if args.ebooks_only and b.get("audio"):
            continue
        if args.audio_only and not b.get("audio"):
            continue
        if q:
            hay = f"{b.get('title', '')} {b.get('author', '')} {b.get('series', '')}".lower()
            if q not in hay:
                continue

        has_cov = bool(b.get("hasCover"))
        if not has_cov:
            if args.missing or args.force or (q and not args.grayscale):
                candidates.append((b, "fehlend"))
            continue

        if args.force and q:
            candidates.append((b, "force"))
        elif args.grayscale:
            try:
                raw = fetch_bytes(f"{API}/cover/{b['id']}?v={b.get('coverVersion', 1)}")
                if is_grayscale_image(raw, strict=False):
                    candidates.append((b, "grau"))
            except Exception:
                pass
        elif q:
            candidates.append((b, "filter"))

    print(f"{len(candidates)} Ziel-Buecher gefunden.\n")
    if not candidates:
        return

    updated, skipped = 0, 0
    for b, reason in candidates:
        url, label = find_cover(b, args.country, args.delay)
        if not url:
            print(f"  [NICHT GEFUNDEN] {b['title']} ({b.get('author', '')})")
            skipped += 1
            time.sleep(args.delay)
            continue

        print(f"  [{reason.upper()}] {b['title']} -> {label}")
        if args.apply:
            try:
                img = fetch_bytes(url, timeout=20)
                if len(img) < 3500:
                    print("      uebersprungen (Bild zu klein)")
                    skipped += 1
                elif not args.force and Image is not None and is_grayscale_image(img, strict=True):
                    print("      uebersprungen (Treffer ist ebenfalls rein grau)")
                    skipped += 1
                else:
                    upload_cover(b["id"], img)
                    updated += 1
            except Exception as e:
                print(f"      Fehler beim Laden/Upload: {e}")
                skipped += 1
        time.sleep(args.delay)

    if not args.apply:
        print("\nVorschau (Dry-Run) – noch nichts hochgeladen. Zum Uebernehmen '--apply' anhaengen.")
    else:
        print(f"\nFertig: {updated} Cover aktualisiert, {skipped} uebersprungen. In Regal neu laden (F5).")


if __name__ == "__main__":
    main()