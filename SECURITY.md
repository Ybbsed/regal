# Security Policy

## Network & Trust Model

**Regal** is designed as a self-hosted personal media server for a **trusted local network (LAN)** (default port `8765`), enabling seamless sync between your desktop PC, smartphone (PWA), and e-reader (KOReader via OPDS & KOSync) without cloud services.

Key security boundaries:

* **Do not expose directly to the public internet:** Regal serves plain HTTP on `:8765` without TLS and does not include multi-user web UI authentication. For remote access outside your LAN, use a VPN (e.g., WireGuard or Tailscale) or an authenticated TLS reverse proxy.
* **DNS-rebinding protection:** A `Host` header guard permits only `localhost`, direct IP addresses (LAN/VPN), and optional custom hostnames explicitly listed in `REGAL_ALLOWED_HOSTS`.
* **Host-only admin endpoints (`localhost`):** Sensitive endpoints - `/api/config`, `/api/reveal/*`, `/api/delete/*`, `/api/delete-batch`, `/api/upload`, `/api/rescan`, and `/api/lookup/*` - strictly require loopback requests (`127.0.0.1` / `::1`).
* **CSRF protection:** All mutating `/api/*` endpoints enforce `Sec-Fetch-Site`, `Origin`, and `Referer` same-origin checks.
* **KOReader Sync (KOSync) auth:** Credentials use `sha256(md5(password))` for KOReader protocol compatibility and are stored in `regal_data.json` (mode `0600` on Unix). First-run default credentials (`regal`/`regal`) should be changed in Settings.
* **SSRF protection on cover downloads:** Remote cover downloads validate both the initial URL and every redirect hop against HTTPS allowlisted hosts (`*.mzstatic.com`, `*.apple.com`, `*.openlibrary.org`, `*.archive.org`, `books.googleapis.com`).
* **Safe file serving, uploads & deletion:** Uploads are loopback-only, capped at 512 MB, and restricted to supported formats with sanitized paths. Downloads include `X-Content-Type-Options: nosniff` (with `Content-Disposition: attachment` for non-audio files). Deletion moves files to the Windows Recycle Bin when available, falling back to `os.Remove` on unsupported platforms or drives.

## Reporting a Vulnerability

If you discover a security issue, please avoid opening a public issue. Instead, report it privately via **GitHub Security Advisories** (*Security -> Advisories -> Report a vulnerability*) at [github.com/Ybbsed/regal](https://github.com/Ybbsed/regal).