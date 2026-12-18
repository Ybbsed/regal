# Changelog

All notable changes to **Regal** are documented in this file.

## [1.0.0] - 2026-12-18

### Features
* **Pure Go single-binary server (zero external dependencies):** Manages e-books (EPUB, PDF, MOBI, AZW3, FB2), audiobooks (M4B, M4A, MP3, OGG, OPUS, FLAC), and manga/comics (CBZ, CBR, EPUB, PDF).
* **Built-in Web & PWA Audiobook Player:** Full chapter parsing (MP4 `chpl` & QuickTime/Audible chapter tracks, pure-Go MP3 duration parser), bookmarks, sleep timer, per-book playback speed, and cross-device progress sync.
* **KOReader Integration:** Built-in OPDS catalog (with OpenSearch, author, and series feeds) and KOSync server for automatic reading progress sync.
* **BookBridge:** Automatically or manually pairs matching audiobooks and e-books, jumps audio playback to your e-reader progress, and detects missing counterparts.
* **Manga Module:** Groups multi-volume series per directory, sorts volumes/chapters/specials starting from Volume 1, and extracts covers from Volume 1 (CBZ/CBR).
* **Metadata & Duplicate Tools:** Online metadata and cover matching (Apple Books & Open Library), grayscale cover detection, batch apply, and duplicate finder with safe Recycle Bin/Trash deletion.
* **Skin Engine & Bilingual UI (EN / DE):** 8 embedded CSS themes, hot-loadable custom CSS skins in `skins/`, and instant English / German language switching.
* **Windows System Tray:** Native Win32 tray icon with quick menu, background operation, and browser app window launch.

### Security & Stability Hardening
* Restricted `POST /api/config` to loopback (`localhost`) requests and validated configured directory paths.
* Added redirect-hop allowlist validation to prevent SSRF during remote cover downloads.
* Hardened external CBR cover extraction (`unrar`/`7z`) with `--` argument separators, entry validation, 15s execution timeouts, and 16 MiB output caps.
* Added `X-Content-Type-Options: nosniff` and `Content-Disposition: attachment` for non-audio file downloads.
* Extended CSRF guard with `Sec-Fetch-Site` verification and fixed DOM-XSS in the frontend error fallback.
* Added symlink resolution (`filepath.EvalSymlinks`) to deletion path checks, partial-delete state cleanup, and CBR cache cover cleanup.
* Eliminated a data race during re-pairing in `/api/lookup/apply` via Copy-on-Write cloning and switched fields to pointers to preserve omitted overrides.
* Added HTTP `ReadHeaderTimeout`, Windows atomic rename retries, and KOSync percentage clamping.
