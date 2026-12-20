# Regal

> [English Version (README.md)](README.md)

Ein leichter, selbst gehosteter Medienserver für **E-Books, Hörbücher und Mangas** – geschrieben in **Pure Go** ohne externe Abhängigkeiten.

Regal läuft als einzelne ausführbare Datei im Hintergrund (unter Windows direkt im System-Tray) und bietet eine moderne Web-Oberfläche (auch als Smartphone-PWA, auf Deutsch & Englisch), einen **OPDS-Katalog** sowie einen **KOReader-Progress-Sync-Server (KOSync)** im lokalen Netzwerk.

---

## Features

* **Zero Dependencies:** Kompiliert aus reinem Go (Standardbibliothek) zu einer einzigen Binary inkl. eingebetteter Oberfläche und Skins.
* **E-Books, Hörbücher & Mangas:** Unterstützt `.epub`, `.pdf`, `.mobi`, `.azw3`, `.fb2`, `.cbz`, `.cbr`, `.m4b`, `.m4a`, `.mp3`, `.ogg`, `.opus` und `.flac`.
* **Intelligenter Scanner:** Gruppiert mehrteilige Hörbücher (auch über `CD 1`/`Disc 2`-Unterordner), liest ID3v2-, EPUB- und MP4/QuickTime-Kapitel aus und sortiert Manga-Bände/Kapitel automatisch ab Band 1.
* **Integrierter Hörbuch-Player:** Kapitelnavigation, Lesezeichen, Sleep-Timer, variable Geschwindigkeit pro Buch und flüssige Synchronisation zwischen PC und Smartphone.
* **KOReader-Integration:** OPDS-Katalog (`/opds`) und KOSync-Server (`/kosync`) für drahtlosen Buch-Download und Lesefortschritts-Abgleich.
* **BookBridge:** Koppelt zusammengehörige Hörbücher und E-Books (automatisch oder manuell) und zeigt fehlende Gegenstücke in der Bibliothek an.
* **Metadaten- & Duplikate-Tools:** Online-Abgleich (Apple Books & Open Library), Graustufen-Cover-Erkennung und Duplikate-Finder mit sicherer Papierkorb-Löschung.
* **8 integrierte Skins + Custom CSS + DE/EN:** Themes direkt im Browser umschalten, eigene `.css`-Dateien im Ordner `skins/` ablegen und die Sprache in den Einstellungen wechseln.

---

## Schnellstart

```bat
build.bat
```
Oder unter Linux/macOS:
```bash
go build -trimpath -ldflags="-s -w" -o regal .
./regal
```

Tests ausführen:
```bash
go vet ./...
go test -race -v ./...
```

---

## Sicherheit & LAN-Betrieb

Regal ist für **vertrauenswürdige lokale Netzwerke** gedacht: Ein `Host`-Guard schützt vor DNS-Rebinding, Admin-Endpunkte (`/api/config`, `/api/upload`, `/api/rescan`, `/api/lookup/*`, `/api/reveal/*`, `/api/delete*`) sind auf `localhost` beschränkt und mutierende API-Aufrufe prüfen Same-Origin/CSRF. Details stehen in [SECURITY.md](SECURITY.md).

---

## Integrationen & Credits

* **[KOReader](https://github.com/koreader/koreader)** – Open-Source-E-Book-Reader (OPDS-Katalog & KOSync-Protokoll)
* **[Open Library](https://openlibrary.org/)** & **Apple Books Search API** – Optionaler Online-Abgleich für Metadaten und Cover
* **[Media DNA](https://github.com/Ybbsed/media-dna)** – Optionales lokales Cross-Media-Dashboard (liest den Fortschritt über `/api/state`)

Lizenzinfos stehen in [LICENSE](LICENSE).
