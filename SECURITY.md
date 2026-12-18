# Security Policy

## Network & Trust Model

**Regal** is designed as a self-hosted personal media server for a **trusted local network (LAN)** (default port `8765`), enabling seamless sync between your desktop PC, smartphone (PWA), and e-reader (KOReader via OPDS & KOSync) without cloud services.

Key security boundaries:

* **Do not expose directly to the public internet:** Regal serves plain HTTP without TLS and does not include multi-user web UI authentication. For remote access outside your LAN, use a VPN (e.g., WireGuard or Tailscale) or an authenticated TLS reverse proxy.
* **Host-only admin endpoints (`localhost`):** Sensitive endpoints — library configuration (`/api/config`), file manager reveal (`/api/reveal/*`), and file deletion (`/api/delete/*`, `/api/delete-batch`) — strictly require loopback requests (`127.0.0.1` / `::1`).
* **CSRF protection:** All mutating `/api/*` endpoints enforce `Sec-Fetch-Site`, `Origin`, and `Referer` same-origin checks.
* **Password hashing:** The KOReader sync password is stored hashed (`sha256(md5(password))`) in `regal_data.json` (mode `0600` on Unix) and is never sent back to the frontend.
* **SSRF protection on cover downloads:** Remote cover downloads validate both the initial URL and every HTTP redirect hop against a strict HTTPS domain allowlist.
* **Safe file serving & uploads:** Uploads are restricted to supported media formats with sanitized filenames/subdirectories, and downloads include `X-Content-Type-Options: nosniff` (with `Content-Disposition: attachment` for non-audio files).

## Reporting a Vulnerability

If you discover a security issue, please avoid opening a public issue. Instead, report it privately via **GitHub Security Advisories** (*Security -> Advisories -> Report a vulnerability*) at [github.com/Ybbsed/regal](https://github.com/Ybbsed/regal).
