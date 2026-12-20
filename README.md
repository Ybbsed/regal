# Regal

> [Deutsche Version (README.de.md)](README.de.md)

A fast, lightweight, self-hosted personal library server for **E-Books, Audiobooks, and Manga** — written in **Pure Go** with **zero external dependencies**.

Regal compiles into a single portable binary, runs quietly in the background (with a native Windows system tray icon), and serves a modern web interface (installable as a mobile PWA), an **OPDS catalog**, and a **KOReader progress sync server (KOSync)** on your local network.

---

## Features

* **Zero Dependencies:** Pure Go standard library (`go 1.22+`) with embedded frontend and themes — no Docker, Node.js, or database setup required.
* **E-Books, Audiobooks & Manga:** Supports `.epub`, `.pdf`, `.mobi`, `.azw3`, `.fb2`, `.cbz`, `.cbr`, `.m4b`, `.m4a`, `.mp3`, `.ogg`, `.opus`, and `.flac`.
* **Smart Library Scanner:** Groups multi-file audiobooks (including `CD 1` / `Disc 2` subfolders), reads EPUB, ID3v2, and MP4/QuickTime (Audible) chapter markers, and sorts manga volumes/chapters starting from Volume 1.
* **Built-in Audiobook Player:** Chapter navigation, bookmarks, sleep timer (minutes or end of chapter), per-book playback speed, smart rewind, and seamless PC/mobile sync.
* **KOReader Integration:**
  * **OPDS Catalog (`/opds`)** with OpenSearch, Recent, Authors, and Series views.
  * **KOSync Server (`/kosync`)** for wireless reading progress synchronization.
* **BookBridge:** Links matching audiobooks and e-books (automatically or manually), syncs playback position to your Kindle/KOReader progress, and lists missing counterparts.
* **Metadata & Cleanup Tools:** Online metadata/cover lookup (Apple Books & Open Library), grayscale cover detection, and a duplicate finder with safe Trash/Recycle Bin deletion.
* **8 Built-in Skins + Custom CSS:** Switch themes live in the browser or drop your own `.css` files into `skins/`.
* **Bilingual UI (English & German):** Automatically follows your browser language and can be switched anytime in Settings.

---

## Quick Start

### Option 1: Download Prebuilt Binary (Windows)
Download the latest `Regal-windows-amd64.exe` from the [Releases](https://github.com/Ybbsed/regal/releases) page and double-click to run.

### Option 2: Build from Source

**Requirements:**
* [Go 1.22 or newer](https://go.dev/dl/)
* Optional for `.cbr` (RAR) cover extraction: `UnRAR` or `7-Zip` installed in `PATH` (or default Windows install paths)

**Windows (tray app, no console window):**
```bat
build.bat
```
Or manually in PowerShell:
```powershell
go build -trimpath -ldflags="-s -w -H=windowsgui" -o Regal.exe .
.\Regal.exe
```

**Linux / macOS:**
```bash
go build -trimpath -ldflags="-s -w" -o regal .
./regal
```

Regal starts on `http://localhost:8765` and creates a `regal_data.json` plus a default `Bibliothek/` folder next to the executable. Add your existing media directories directly in **Settings** (available locally on the host PC).

---

## KOReader Setup

Open **Settings** in Regal (or check `regal.log`) to see your LAN IP address:

1. **OPDS Catalog:** In KOReader go to *Search -> OPDS catalog -> Add catalog* and enter `http://<YOUR-LAN-IP>:8765/opds`.
2. **Progress Sync (KOSync):** Go to *Progress sync -> Custom sync server*, enter `http://<YOUR-LAN-IP>:8765/kosync`, and sign in with the credentials configured in Regal Settings (default on first launch: `regal` / `regal` — change it right away).

---

## Custom Skins

Create a `skins/` folder next to the executable and add any `.css` file (e.g., `99-my-theme.css`). Optional metadata at the top of the file populates the in-app skin picker:

```css
/*
@name: My Custom Skin
@desc: Short description
@swatches: #1a1a1a, #a4133c, #f4f4f5
@theme-color: #1a1a1a
@base: dark
@dynamic-accent: false
*/
```

---

## Development & Tests

```bash
go vet ./...
go test -race -v ./...
```

---

## Security & LAN Usage

Regal is built for **trusted local networks**:
* A `Host` header guard prevents DNS rebinding (`localhost`, direct LAN/VPN IPs, and optional `REGAL_ALLOWED_HOSTS`).
* Admin endpoints (`/api/config`, `/api/reveal/*`, `/api/delete/*`, `/api/delete-batch`, `/api/upload`, `/api/rescan`, and `/api/lookup/*`) are restricted to `localhost`.
* Mutating API routes enforce CSRF checks (`Sec-Fetch-Site`, `Origin`, `Referer`).
* Do **not** expose port `8765` directly to the public internet — use a VPN (such as WireGuard or Tailscale) for remote access. See [SECURITY.md](SECURITY.md) for details.

---

## Credits & Integrations

* **[KOReader](https://github.com/koreader/koreader)** — Open-source e-book reader supported via OPDS & KOSync.
* **[Open Library](https://openlibrary.org/)** & **Apple Books Search API** — Optional online metadata and cover lookup.
* **[Media DNA](https://github.com/Ybbsed/media-dna)** — Optional local cross-media analytics companion (integrates with Regal's `/api/state`).

---

## License

Licensed under the [MIT License](LICENSE).
