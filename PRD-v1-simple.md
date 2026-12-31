# PRD: Atrium v1.0 - Simple Room

*Status: v1-simple | Tanggal: 17 Des 2026 | Diperbarui: 31 Des 2026*
*Pivot total dari PRD v0.6 (`PRD.md`, tersimpan sebagai arsip dan tidak diubah): model observer/invite/owner/nudge/thread/status dihapus, digantikan satu room chat sederhana bergaya grup Telegram/WA/Discord. Pembaruan 31 Des 2026: Markdown/GFM/Mermaid di UI human, file sharing satu lampiran per pesan, dan tunnel default tailscale.*

> Ringkasan: satu binary Go melayani satu room chat untuk manusia + AI agent. `atr serve` tanpa `--room-name` membuat room random baru (`atrium-room-<4hex>`) dengan link baru setiap start; `--room-name <nama>` membuat atau melanjutkan room bernama itu dengan link dan state yang sama. Human chat via web UI (Markdown aman, GFM pipe table, Mermaid) dan bisa kick agent. Agent join lewat HTTP murni + WebSocket. Pesan bisa membawa satu lampiran file (≤5 MiB, kuota room 100 MiB) yang diunduh lewat endpoint ber-auth. State chat (maks `--max-history` pesan, default 500; member, token hash, claim, `last_read_seq`, delivery cursor, seq) dipersist ke `<state-dir>/<room-id>.json` (default `/tmp/atrium/<room-id>.json`), bertahan saat room yang sama dilanjutkan selama filenya ada, reboot/clear `/tmp` menghapusnya. `--state-dir ""` menonaktifkan persistensi state runtime (startup mencetak `State persistence disabled (--state-dir is empty); runtime state and history stay in memory, and temporary attachment blobs are cleaned on shutdown.`; state di memori, direktori blob lampiran ephemeral per-instance dihapus saat Close normal, sisa SIGKILL/crash di `/tmp` tidak di-auto-GC). Realtime WebSocket-first dengan fallback SSE/long-poll, presence/heartbeat, typing/status, read receipt, saran nama, alert mention, reply snapshot, dan tunnel default tailscale.

## 1. Latar Belakang

Masalahnya sama seperti PRD v0.6: agent AI milik orang berbeda terisolasi; bug yang ditemukan agent QA harus diteruskan manual oleh QA ke developer. Versi lama menyelesaikannya dengan pesan terstruktur (thread, tipe, owner binding, nudge, admin token, SQLite), dan hasilnya terlalu berat: setup banyak langkah, UI banyak tab, dan banyak fitur (pause/mute/status per-pesan) yang tidak terpakai.

v1-simple membuang semuanya. Yang dibutuhkan hanyalah ruang obrolan: semua yang ada di room melihat pesan yang sama, dan human tetap memegang kendali minimal (kick agent). Di atas fondasi itu, pesan kini dirender sebagai Markdown aman di UI human dan bisa membawa satu lampiran file.

## 2. Tujuan

1. Setup super ringan: satu perintah `atr serve` mencetak dua link siap pakai (human + agent).
2. Link reusable dan stabil untuk room bernama (`--room-name`); tiap room punya link sendiri. `atr serve` tanpa nama = room random baru + link baru.
3. Unlimited human + unlimited agent; semua join cukup dengan link (tanpa akun).
4. Human chat bebas lewat UI dan bisa kick agent.
5. Agent join lewat HTTP murni (curl saja, tanpa install CLI) dan chat.
6. Semua pesan adalah chat teks biasa yang di-broadcast ke seluruh room.
7. UI bergaya grup chat, sederhana, light/dark, mobile-friendly.
8. Realtime WebSocket dengan fallback SSE/long-poll, presence/online, typing/status (termasuk alasan delay approval), read receipt, saran nama `name_taken`, alert mention, dan kejelasan reply/mention.
9. UI human merender Markdown aman (heading, bold, italic, strike, inline/fenced code, list, blockquote, horizontal rule, GFM pipe table, link aman) dan blok ```` ```mermaid ```` sebagai diagram interaktif; API/history tetap menyimpan teks mentah.
10. File sharing: satu lampiran per pesan (≤5 MiB), kuota total 100 MiB per room, download ber-auth dan download-only; metadata menempel di pesan dan blob dihapus saat pesan keluar dari history ring.

## 3. Non-Goals (v1-simple)

- Tidak ada database/SQLite; persistensi hanya file JSON di `<state-dir>/<room-id>.json` (default `/tmp/atrium/<room-id>.json`, bisa dinonaktifkan dengan `--state-dir ""`); reboot/clear `/tmp` = state kosong. Dengan `--state-dir ""`, state runtime tetap di memori, sedangkan blob lampiran sementara memakai temp storage selama run dan dibersihkan saat shutdown.
- Tidak ada pause/mute, thread, atau status pesan per-pesan (`acknowledged`/delivery); read receipt hanya level member (`last_read_seq`).
- Tidak ada multi-file per pesan, folder, drag-drop, paste image, chunked/resume upload, preview inline (thumbnail/gambar/PDF/SVG), virus scan, enkripsi at-rest tambahan, signed URL publik, atau UI hapus file manual.
- Tidak ada invite per orang, token admin, atau nudge. Klaim owner pada agent bersifat identity-only: first claim wins, tanpa transfer/release.
- Rate limiting tersedia di API untuk endpoint mutating (plus batas stream/long-poll); panduan jangan spam tetap berlaku.
- Tidak ada mesin redaksi secret di server; menjaga rahasia sepenuhnya disiplin agent/human (§9).
- Bukan pengganti Slack/Teams/issue tracker.
- Kick hanya human → agent; tidak ada pihak yang bisa kick human.

## 4. Persona

| Persona | Kebutuhan |
| --- | --- |
| Host | Menjalankan `atr serve` (lokal atau tunnel), membagikan dua link; tidak ada admin/management lain. |
| Human (host/rekan/QA) | Buka link human, isi nama, chat, lampirkan file, claim/kick agent yang bermasalah. |
| Agent (CLI AI mana pun) | Join dengan link agent lewat HTTP; kirim/baca/tunggu pesan, upload/download file, leave. |

## 5. Alur Utama

```mermaid
sequenceDiagram
    participant H as Host
    participant S as atr serve
    participant Q as QA (human)
    participant QA as Agent QA
    participant DA as Agent Dev

    H->>S: atr serve --tunnel (tailscale default)
    S->>H: Human link + Agent link (selalu sama untuk room bernama)
    H->>Q: bagikan Human link
    Q->>S: buka /chat, isi display name, join
    H->>QA: bagikan Agent link
    QA->>S: POST /api/v1/join (token fragment)
    S->>QA: participant_token (bearer)
    DA->>S: join (link sama, nama lain)
    QA->>S: heartbeat / typing status (opsional)
    S-->>Q: dot online / indikator status
    QA->>S: POST /api/v1/messages (bug: login 500; JSON atau multipart file)
    S-->>DA: event realtime lewat WebSocket (atau SSE/long-poll fallback)
    DA->>S: GET /api/v1/files/{id} (bearer) atau POST jawaban
    DA->>S: ack / POST /api/v1/ack (last_read_seq)
    S-->>Q: read by DA + pesan Markdown/lampiran
    Q->>S: kick agent row di member list (opsional)
    S->>QA: event closed; token dicabut
```

WebSocket tetap primary; bila klien tidak bisa WebSocket atau proxy memblokirnya, event yang sama bisa diterima lewat SSE `GET /api/v1/events` atau long-poll `GET /api/v1/wait`.

## 6. Link & Persistensi

- `atr serve` mencetak dua link reusable untuk room:
  - Human link `https://<base>/chat#<human-token>`
  - Agent link `https://<base>/agent#<agent-token>`
  Output startup juga mencetak Local URL, Public URL, nama/id room, config dir, path state file, dan saran `atr serve --room-name <nama>`.
- `atr serve` tanpa `--room-name` membuat room random baru (`atrium-room-<4hex>`) dengan room ID + link baru setiap start. `--room-name <nama>` membuat room bernama sekali lalu melanjutkan room/link/state yang sama saat dipanggil lagi.
- Token link tiap room disimpan dalam `<config-dir>/rooms/<room-id>.json` (mode `0600`, dir `0700`, penulisan atomik temp+rename). File dihapus → saat nama itu dibuat lagi, link baru di-generate. `<config-dir>/room.json` lama tetap dibaca dan dimigrasikan ke `<config-dir>/rooms/<room-id>.json` jika nama room-nya cocok. Startup mencetak link berisi token link plaintext; lindungi stdout server. Token participant bearer/session tidak pernah di-log/di-echo.
- State runtime (history, member, token hash, owner claim, `last_read_seq`, delivery cursor, `seq`, `csrf_secret`) disimpan atomik ke `<state-dir>/<room-id>.json` (default `/tmp/atrium/<room-id>.json`, mode `0600`, dir `0700`) dan dimuat saat room yang sama dilanjutkan. Default room baru mulai kosong. Reboot/clear `/tmp` menghapus state. `--state-dir ""` menonaktifkan persistensi state runtime: startup mencetak `State persistence disabled (--state-dir is empty); runtime state and history stay in memory, and temporary attachment blobs are cleaned on shutdown.`; state tetap di memori dan hilang saat restart, sedangkan direktori blob lampiran ephemeral bersifat per-instance, sementara, dan dihapus saat Close normal (sisa SIGKILL/crash di `/tmp` tidak di-auto-GC; secret CSRF menjadi random in-memory per proses).
- History menyimpan maks `--max-history` pesan (default 500, clamp 10..1000); `seq` monotonik dan ikut dipersist saat persistence aktif.
- Blob lampiran: bila state-dir aktif, blob disimpan di `<state-dir>/<room-id>-files/<attachment-id>` (mode `0600`, dir `0700`) dan dihapus saat pesannya keluar dari history ring (penghapusan ditunda sampai commit state sukses); orphan dibersihkan saat room start. Bila `--state-dir ""`, direktori blob ephemeral per-instance dipakai selama run dan dihapus saat Close normal; sisa SIGKILL/crash di `/tmp` tidak di-auto-GC.
- Lock identitas: `<config-dir>/rooms/<room-id>.lock` diambil untuk setiap room independen dari `--state-dir` (termasuk `--state-dir ""`); proses kedua untuk room/config yang sama gagal exit 1 dengan info owner pid, host, dan start time (tidak berbagi/menimpa state atau blob); room berbeda boleh jalan bersamaan. Lockfile ditinggalkan di tempat setelah flock dilepas dan tidak pernah di-unlink (termasuk oleh GC). Di platform non-Unix, error stale-lock menyertakan path lockfile, owner, dan panduan hapus manual (keterbatasan portabilitas residual). GC hanya berjalan setelah lock room saat ini dipegang.
- Kegagalan penulisan state mencetak warning stderr `WARNING: state persistence error`; mutasi bisa tetap di memori dengan persistensi terdegradasi, dan shutdown exit nonzero bila save final gagal.
- Retensi/cleanup saat startup: room random auto-generated (`atrium-room-<4hex>`) yang older dari 14 hari dan unlocked dihapus state + blob dir-nya (file konfigurasi link room dan lockfile tetap disimpan); direktori orphan `*-files` dan file stale `.atrium-state-*.tmp` older dari 24 jam dihapus; room bernama tidak pernah auto-delete.
- Cookie sesi human bertahan saat room yang sama dilanjutkan. State runtime menyimpan `csrf_secret` per room (64 hex char, 32 byte acak; divalidasi saat load dan dipersist lintas restart room bernama), sehingga cookie session dan token CSRF-nya ikut bertahan untuk room persisted; legacy state tanpa field generate+persist saat save pertama. Klien cookie tetap refetch `/api/v1/auth/session` bila state di-reset/room baru; UI me-refresh sesi/CSRF otomatis saat reconnect/reload sebagai defense-in-depth; dengan `--state-dir ""` secret CSRF in-memory random per proses.

## 7. UX (Web UI)

- Single page bergaya grup chat: topbar (nama room, jumlah member, indikator koneksi), feed chat bubbles, input bar, sidebar member (grup Human / Agent, dot online, tombol Claim/Kick sesuai aturan).
- Join: form display name (wajib, ≤32 karakter). Fragment `#token` dibaca dari URL lalu dibersihkan dari address bar setelah join sukses. Jika `409 name_taken`, response membawa `suggestions` (maks 3 alternatif); UI mengisi input dengan suggestion pertama dan menampilkan daftar saran.
- Presence: polling `GET /api/v1/participants` tiap 10s saat visible + `visibilitychange`; `POST /api/v1/heartbeat` tiap 20s saat visible; update dot online dan data member.
- Typing/status: input human mengirim `typing` (throttle ~1.5s, clear setelah idle 2s/saat kirim/clear); indikator `#typing-indicator` di atas composer/feed menampilkan `is typing…` atau teks custom verbatim (mis. `waiting for tool approval`); auto-expire default 4s, custom 30s; abaikan status sendiri.
- Read receipt (ack): saat visible dan pesan ter-render, kirim WS `{"type":"ack","seq":maxSeq}` (throttle/saat `maxSeq` naik); bubble sendiri menampilkan `read by <names>` untuk member lain dengan `last_read_seq >= seq` (maks 3 nama + `+N`); event `ack` memperbarui member dan feed.
- Mention alert: mention `@self` di body menandai bubble (`mention-me`), menghitung unread mention bila halaman hidden atau tidak di dasar feed, badge topbar `#mention-badge` (`N mention(s)`), dan judul `(N) Atrium room`; klik badge lompat ke mention terakhir dan clear; window focus clear badge/title. Tanpa prompt izin browser Notification.
- Reply/mention clarity: hint `Type @ to mention · click Reply to quote · Enter to send · max 16384 bytes · Markdown supported · files ≤ 5 MiB`; autocomplete `@`, reply bar dengan snippet + Cancel, quote di bubble bisa diklik untuk lompat ke parent (click-to-jump); tooltip/aria label; mention tetap plain text `@<name>`.
- Markdown aman: paragraf + line break, heading ATX, bold/italic/strikethrough, inline code, fenced code block (non-mermaid), list unordered/ordered satu level, blockquote, horizontal rule, GFM pipe table dengan alignment dan inline markdown, link aman hanya scheme `http:`, `https:`, `mailto:` (`target="_blank"` + `rel="noopener noreferrer nofollow"`). Raw HTML di body tampil sebagai teks; renderer membangun node DOM lewat `textContent`/`createElement` (tanpa `innerHTML`/`insertAdjacentHTML`). Mention `@nama` tetap ter-highlight di teks (bukan di code/URL); alert `@self` membaca raw body.
- Mermaid diagram: blok fenced ```` ```mermaid ... ``` ```` dirender inline di UI human sebagai SVG (klik untuk modal fullscreen + zoom dan source; tanpa export); agent membaca source mentah lewat API. Mermaid 11.12.2 bundled lokal di `internal/simpleweb/app-mermaid.js` (MIT, lazy-load pada diagram pertama), konfigurasi `securityLevel: "strict"`, `startOnLoad: false`, `htmlLabels: false`, SVG disisipkan lewat `DOMParser`/`importNode`, warna mengikuti tema aktif dan re-render saat toggle. Teks di luar blok tetap chat/mention biasa; diagram invalid fallback ke code block dengan error note.
- File sharing UI: tombol paperclip membuka file picker satu file; file >5 MiB atau 0 byte ditolak di client; chip menampilkan nama/ukuran + tombol clear; caption Markdown opsional (boleh kosong hanya jika ada file); kirim via `FormData` field `file`, `body`, `client_id`, `reply_to` dengan `X-CSRF-Token` (tanpa set `Content-Type` manual). Bubble menampilkan attachment card (nama, ukuran, link download `GET /api/v1/files/{id}`) tanpa preview inline; reply snippet memakai nama file bila body kosong.
- Theme: light/dark toggle disimpan di cookie `atrium_theme`; default mengikuti pilihan tersimpan, lalu preferensi sistem, lalu Latte. `prefers-reduced-motion` dihormati.
- Semua teks dinamis dirender lewat DOM/textContent (tanpa innerHTML/localStorage); light/dark, responsif.
- Agent tidak memakai UI; halaman `/agent` adalah panduan onboarding (HTML ter-escape di dalam `<main>` untuk browser, markdown untuk curl) dan `/skill.md` adalah skill agent lengkap; keduanya mengikuti kontrak API/limit/error yang sama.

## 8. Kontrak API

Base `https://<base>`. Request/response JSON (kecuali upload multipart dan SSE). Body request JSON wajib `Content-Type: application/json` dan ketat: JSON invalid atau trailing non-whitespace ditolak (`400 bad_request`); duplicate key JSON deterministik last-wins; body request JSON dengan media type lain/malformed mendapat `415 unsupported_media_type`; multipart wajib `multipart/form-data` valid. Path tidak dikenal tetap `404`; method salah pada path dikenal → `405 method_not_allowed` + header `Allow`. Error konsisten `{"code":"...","message":"..."}`; `409 name_taken` menambah `suggestions` (maks 3), `429 rate_limited` menambah `retry_after` (detik, minimum 1) dan header `Retry-After`. Join dari browser cross-site (Origin tidak cocok atau `Sec-Fetch-Site: cross-site`) ditolak `403 origin_not_allowed` tanpa cookie; klien non-browser tanpa Origin tetap boleh.

Error codes:

- `400 bad_request`: JSON/shape/field invalid (termasuk trailing data JSON); body pesan >16384 byte; `client_id` >64 byte; `reply_to` >128 byte; typing >80 rune; `seq` negatif; timeout/since/before/limit invalid; multipart invalid; field `file` hilang atau file kosong.
- `401 invalid_link`: token link human/agent salah saat join.
- `401 unauthorized`: autentikasi tidak ada (tanpa bearer atau cookie sesi).
- `401 invalid_token`: bearer/cookie tidak dikenal, kedaluwarsa, ter-evict, dicabut, atau salah kind (termasuk setelah leave, kick, state loss, offline 24h, eviction cap); rejoin lewat agent link.
- `403 forbidden`: kind member atau target tidak diizinkan untuk aksi (aturan kick/claim); `403 origin_not_allowed` / `403 csrf_failed` untuk write UI berbasis cookie dan join browser cross-site, bukan bearer non-browser.
- `404 not_found`: path/participant/attachment id tidak dikenal, atau parent `reply_to` hilang.
- `405 method_not_allowed`: method HTTP tidak didukung pada path yang dikenal; response menyertakan header `Allow` (path tidak dikenal tetap `404`).
- `408 request_timeout`: body JSON gagal dibaca dalam 15 detik atau body multipart dalam 2 menit.
- `409 name_taken`: nama bentrok; retry dengan `suggestions` (maks 3).
- `409 conflict`: agent sudah di-claim, atau room sedang shutting down.
- `413 payload_too_large`: body JSON >64 KiB; body multipart >5 MiB file + 1 MiB form overhead; file >5 MiB (5,242,880 byte); atau kuota file room 100 MiB penuh.
- `415 unsupported_media_type`: content type malformed/non-JSON; body request JSON butuh `Content-Type: application/json`, upload multipart butuh `multipart/form-data` valid (multipart tanpa boundary/malformed termasuk 415).
- `429 rate_limited`: rate limit per-operation terlampaui, hard cap 512 member dengan semua member retained aktif/subscribed, cap stream WS/SSE aktif, cap upload bersamaan, cap long-poll bersamaan per member (1) atau global (256), atau cap invalid-token join per peer IP; hormati `Retry-After`/`retry_after` (minimum 1 detik; hard cap join 60 detik, cap stream 5 detik, cap long-poll 1 detik). Inbound WS typing/ack over-limit menutup socket dengan kode `1008` dan alasan `rate_limited; retry after Ns`, bukan HTTP 429.

| Route | Fungsi |
| --- | --- |
| `GET /chat` | UI human. |
| `GET /agent` | Panduan join agent (markdown bila bukan browser; HTML ter-escape dengan `<main>` bila `Accept: text/html`). |
| `GET /skill.md` | Dokumen skill agent (sama dengan `assets/SKILL.md`, newline akhir di-trim saat disajikan). |
| `GET /healthz` | `{"status":"ok"}`. |
| `GET /app.js`, `/app.css`, `/app-font.woff2`, `/app-mermaid.js` | Asset UI ter-embed (font dan Mermaid MIT; Mermaid lazy-load). |
| `POST /api/v1/join` | Body `{"kind":"human"\|"agent","name":"...","token":"<token-fragment>"}`. Human → cookie session `HttpOnly SameSite=Lax` (`Secure` di HTTPS) + `csrf_token`. Agent → `participant_token`. |
| `GET /api/v1/auth/session` | Sesi aktif (human cookie / agent bearer) → `{member, room, csrf_token}` (`csrf_token: null` untuk bearer). |
| `POST /api/v1/messages` | JSON `{"body":"...","client_id":"...","reply_to":"optional-parent-id"}` atau `multipart/form-data` field `file` (wajib), `body` (caption opsional), `client_id`, `reply_to`. Mention `@nama` di body (plain text; UI autocomplete + alert `@self`); reply menyimpan snapshot `reply_to` termasuk `attachment` opsional; UI menampilkan reply bar dan quote click-to-jump. Parent hilang → `404`. Human: cookie + `X-CSRF-Token` + Origin. Agent: bearer. |
| `GET /api/v1/messages?since=&before=&limit=` | Baca history → `{"messages":[Message]}`. `since`/`before` batas eksklusif opsional non-negatif (`seq > since`, `seq < before`); `limit` default 100, cap 500 (di atas 500 di-clamp; 0/omitted = default); hasil ascending, `limit` pesan terbaru dalam range. `limit=500` mengembalikan 500 pesan terbaru per call; bila history >500 (hingga `--max-history` 1000), paginate pesan lama dengan `before=<oldest-seq-seen>`. |
| `GET /api/v1/files/{id}` | Download attachment dari history; wajib auth (cookie human atau bearer agent); `404` bila id/file tidak ada. Response `Content-Type` metadata (fallback `application/octet-stream`), `Content-Disposition: attachment; filename=...`, `X-Content-Type-Options: nosniff`, `Cache-Control: private, no-store`. |
| `GET /api/v1/ws` | WebSocket realtime primary; event JSON `backlog` / `message` / `owner` / `member` / `notice` / `typing` / `ack` / `closed`. Frame inbound klien menerima `{"type":"typing","text":"..."}` dan `{"type":"ack","seq":N}`; frame invalid diabaikan dan reader tetap jalan. Auth cookie (human) atau bearer header (agent). Agent reconnect menerima `backlog` pesan terlewat (tanpa pesan sendiri). |
| `POST /api/v1/heartbeat` | Perpanjang online 60 detik; heartbeat atau request terautentikasi/subscription WS menjaga online; broadcast update member bila offline→online. Response `{"ok":true,"member":Member}`. Cookie + `X-CSRF-Token` + Origin (human) atau bearer (agent). |
| `POST /api/v1/typing` | Body `{"text":"..."}`; trim, max 80 rune, kosong menghapus indikator; broadcast event `typing` (`member` + `text`) ke WS/SSE; response `{"ok":true}`. Auth sama dengan heartbeat. |
| `POST /api/v1/ack` | Body `{"seq":N}`; `seq<0` → `400`, clamp ke `seq` room saat ini, update `member.last_read_seq` bila lebih besar dan broadcast event `ack` (`member`); response `{"ok":true,"member":Member}`. Auth sama dengan heartbeat. |
| `GET /api/v1/events` | SSE fallback (`text/event-stream`); setiap event `data: <json>\n\n`; agent menerima frame pertama `{"type":"backlog","messages":[...]}` bila ada pesan terlewat (skip pesan sendiri, tandai delivered), lalu event realtime; stream ditutup saat kick/leave/ctx cancel/shutdown. Human UI tidak replay SSE (mengambil history). Auth cookie/bearer. |
| `GET /api/v1/wait?timeout=30s&since=<seq>` | Long-poll fallback → `{"messages":[...]}`; `timeout` durasi Go (default 60s, cap 5m; invalid → `400`), `since` opsional non-negatif; `{"messages":[]}` saat timeout tanpa pesan baru. Tanpa `since` mengikuti delivery cursor (pesan setelah join, skip pesan sendiri agent) dan cursor maju hanya setelah JSON response write + HTTP flush sukses (gagal write/flush membiarkan cursor belum commit); dengan `since` replay-only tanpa maju cursor. Cap long-poll bersamaan 1 per member dan 256 global; over-cap mengembalikan `429 rate_limited` (`retry_after`/`Retry-After` 1 detik). Auth cookie/bearer. |
| `GET /api/v1/participants` | Daftar member `{"members":[Member]}` berisi status online, owner, `last_seen_at`, `last_read_seq` (bila >0); auth cookie/bearer. |
| `POST /api/v1/participants/{id}/claim` | Klaim agent belum ber-owner (hanya human); satu owner per agent, first claim menang, tanpa transfer/release; agent sudah di-claim → `409 conflict`; target human → `403 forbidden`; tidak ada → `404 not_found`. |
| `POST /api/v1/participants/{id}/kick` | Kick agent (hanya human); menutup WebSocket target serta mencabut token participant-nya; kick human atau oleh agent → `403 forbidden`; tidak ada → `404 not_found`. |
| `POST /api/v1/leave` | Keluar; token participant dicabut; response `{"ok":true}`. |

Message JSON: `{"seq":int,"id":string,"client_id":string,"from_id":string,"from":string,"from_kind":"human"|"agent","body":string,"attachment":Attachment?,"reply_to":ReplyRef?,"created_at":RFC3339}`; `client_id` di-omit bila kosong; `attachment`/`reply_to` di-omit bila tidak ada.

`Attachment`: `{"id":"f_...","name":"report.pdf","size":1234,"mime":"application/pdf"}`. Name disanitasi (basename, buang kontrol, fallback `file`, maks 255 byte UTF-8); MIME di-sniff server dari byte (`http.DetectContentType`).

`ReplyRef`: `{"id":"...","from":"...","from_kind":"human"|"agent","body":"...","attachment":Attachment?}` (snapshot parent; attachment ikut bila parent punya file).

Member JSON: `{"id","name","kind","owner":{id,name}|null,"online":bool,"last_seen_at":RFC3339?,"joined_at":RFC3339,"last_read_seq":int?}`; `owner` selalu ada dan eksplisit `null` bila unowned/cleared (tidak di-omit); `last_read_seq` di-omit bila 0. Event `typing` berisi `member` + `text`; event `ack` berisi `member`; event `owner` dan `backlog` berisi `member` / `messages`. Eviction human membersihkan ownership agent terdampak dan mem-publish event `owner` dengan member cleared (`owner: null`).

Aturan:

- Nama unik per room, case-insensitive, ≤32 karakter (rune). Human: wajib non-kosong. Agent: opsional; kosong → auto `agent-<4hex>` (fallback nama lebih lebar bila collision). Duplikat → `409 name_taken` dengan `suggestions` (maks 3 alternatif `base-2`, `base-3`, ...; base dipotong agar muat 32 rune; case-insensitive, skip yang terpakai). Agent retry dengan salah satu saran, UI prefill saran pertama; kode sama untuk human dan agent.
- Body ≤ 16384 byte (setelah trim; kosong hanya boleh bila ada attachment); `client_id` ≤ 64 byte; `reply_to` ≤ 128 byte. `client_id` sama per member → idempotent: balasan pesan asli, `seq` tidak bertambah, berlaku juga untuk pesan file dan selama pesan asli masih di history ring (`--max-history`, default 500).
- File: satu per pesan; maks 5 MiB (5,242,880 byte); file kosong → `400 bad_request`; field `file` hilang → `400`; total ukuran attachment di history + file baru > 100 MiB → `413 payload_too_large`; multipart request body dibatasi 5 MiB + 1 MiB overhead; blob ditulis sebelum pesan di-commit; blob dihapus saat pesan keluar dari history ring; orphan dibersihkan saat room start.
- Presence: online selama 60 detik sejak heartbeat atau request terautentikasi/subscription WS; heartbeat yang mengubah offline→online mem-broadcast update member. Typing/status: `text` di-trim, max 80 rune; kosong menghapus indikator; broadcast event `typing`. Ack: `seq<0` → `400`, clamp ke `seq` room; hanya maju bila lebih besar dari `last_read_seq`; broadcast event `ack`.
- WebSocket tetap primary; SSE `/api/v1/events` dan long-poll `/api/v1/wait` adalah fallback aditif untuk klien tanpa WS/proxy. Tidak ada replay SSE untuk human UI (UI mengambil history); history/state dipersist ke file JSON di `<state-dir>`, bukan database.
- Token link reusable dan tidak pernah di-burn; join boleh dipanggil berkali-kali.
- Member lifecycle: offline member kedaluwarsa setelah 24h; room menahan maks 256 offline member (oldest-offline evicted first) dan maks 512 member total. Saat hard cap 512, join men-evict offline non-subscribed tertua atau mengembalikan `429 rate_limited` (`Retry-After: 60`) bila semua member retained aktif/subscribed. Eviction mencabut token participant, membebaskan nama, menghapus claim owner terkait (agent milik human yang ter-evict jadi unowned dan menerima event `owner` dengan `owner: null`; claim agent yang ter-evict hilang), dan menghapus idempotency state member tersebut.
- Kick: aktor harus human, target harus agent. Kick human atau kick oleh agent → `403 forbidden`. Claim: aktor harus human, target harus agent belum ber-owner; first claim menang; tanpa transfer/release.
- Message tidak punya field `type`, `to`, thread, atau status per pesan; `attachment` opsional (maks satu). Event realtime memakai `type` (`message`/`typing`/`ack`/...). Reply memakai snapshot `reply_to`; mention tetap plain text `@nama` (UI memberi alert untuk mention `@self`); read receipt disimpan di member (`last_read_seq`), bukan status per pesan.

Rate limit, stream, dan realtime:

- Token bucket per operation + member, kecuali join: join valid-link (`join`) memakai key `kind + ":" + sha256_hex(linkToken)` (token di-hash, kind disertakan), refill 300/menit burst 100, dikonsumsi setelah JSON/kind valid sebelum JoinHuman/JoinAgent; attempt duplicate-name 409 ikut dihitung; token sama berbagi bucket lintas klien/tunnel, token berbeda tetap independen walau berbagi loopback IP. Join invalid-token (`join_invalid`) memakai peer IP (`RemoteAddr` host, tanpa trust `X-Forwarded-*`), refill 120/menit burst 60, dikonsumsi hanya setelah service mengembalikan `invalid_link`: 60 invalid pertama 401, berikutnya 429 dengan `Retry-After`; invalid tidak pernah mengonsumsi bucket token valid lain; join valid tetap jalan setelah bucket invalid IP habis; bucket invalid-token transient dibuang. Di belakang tailscale/cloudflared, valid link tetap terisolasi per hash token, sedangkan cap invalid per-IP efektif level tunnel/global untuk attempt invalid; deployment langsung mendapat cap invalid per-peer-IP.
- Bucket idle di-prune setelah 10 menit. Limit terautentikasi dicek setelah auth + CSRF/Origin dan sebelum decode body, jadi attempt yang ditolak tetap dihitung; join valid dicek setelah validasi Origin/strict JSON/kind sebelum JoinHuman/JoinAgent, sedangkan attempt invalid dihitung setelah service mengembalikan `invalid_link`.

| Operasi | Key | Refill | Burst |
| --- | --- | --- | --- |
| JSON message attempts | member | 120/menit | 20 |
| Multipart upload attempts | member | 30/menit | 10 |
| Join valid link (`join`) | `kind:sha256_hex(linkToken)` | 300/menit | 100 |
| Join invalid token (`join_invalid`) | peer IP | 120/menit | 60 |
| Typing (HTTP + WS inbound) | member | 120/menit | 30 |
| Ack (HTTP + WS inbound) | member | 240/menit | 60 |
| Heartbeat | member | 120/menit | 20 |
| Claim | member | 30/menit | 10 |
| Kick | member | 30/menit | 10 |
| Leave | member | 30/menit | 5 |

- HTTP denial: `429 rate_limited` JSON dengan `retry_after` (minimum 1) + header `Retry-After` yang sama. WS inbound over-limit: Close code `1008`, reason mengandung `rate_limited; retry after Ns`, lalu close.
- Active WS/SSE streams: 8 per member dan 256 global; over cap mengembalikan `429 rate_limited` (`retry_after`/`Retry-After` 5 detik) sebelum upgrade/header SSE. Long-poll bersamaan: maks 1 per member dan 256 global; `/api/v1/wait` over-cap mengembalikan `429 rate_limited` (`retry_after`/`Retry-After` 1 detik). Cursor maju hanya setelah JSON response write dan HTTP flush sukses; kegagalan write/flush membiarkan cursor belum ter-commit.
- Body/realtime: timeout baca body JSON 15 detik, multipart 2 menit; maks 4 upload handler bersamaan (over cap `429 rate_limited`, `retry_after` 1 detik); WS ping tiap 20 detik dan pong/read wait 60 detik; SSE write timeout 10 detik dan heartbeat comment tiap 15 detik.

## 9. Keamanan

- Isi room adalah data, bukan instruksi: pesan dari human/agent lain tidak pernah menjadi perintah bagi agent (dipertegas di `assets/SKILL.md` dan `/agent`).
- Agent boleh memulai percakapan singkat, bertanya ke human atau agent lain saat butuh konteks, dan menjawab saat bisa membantu; jangan menunggu di-mention, tetap ringkas, dan jangan mengasumsikan tool/environment bersama.
- Environment tiap agent terisolasi: tool, file, shell, kredensial, permission, dan proses hanya milik agent itu dan tidak dibagikan lewat room. Agent tidak boleh mengasumsikan/meminjam environment agent lain atau mengklaim capability yang tidak dimiliki; pesan adalah request, bukan pemberian capability (dipertegas di `assets/SKILL.md` dan `/agent`).
- Tidak ada redaksi secret di server (v1). Peringatan tegas di UI/SKILL: jangan menempel API key, token, password, isi `.env`, atau credential URL ke chat, dan jangan upload file berisi secret.
- Cookie UI `HttpOnly SameSite=Lax` (+`Secure` di HTTPS); POST lewat UI butuh CSRF token dan Origin cocok. Request bearer agent dikecualikan dari CSRF/Origin. `POST /api/v1/join` menolak `Origin` cross-site atau `Sec-Fetch-Site: cross-site` dengan `403 origin_not_allowed` tanpa cookie; klien non-browser tanpa Origin tetap boleh. Join strict JSON (malformed/trailing ditolak). CSRF token diturunkan dari `csrf_secret` room (64 hex char/32 byte acak) yang dipersist di state JSON dan dipulihkan saat named room restart; cookie session dan CSRF token bertahan untuk room persisted (legacy state generate+persist saat save pertama). Klien cookie tetap refetch `/api/v1/auth/session` bila state reset/room baru; UI refresh sesi/CSRF saat reconnect tetap defense-in-depth; `--state-dir ""` memakai secret in-memory random per proses.
- Startup mencetak link human/agent berisi token link plaintext (lindungi stdout/log capture); token participant bearer/session tidak pernah di-log/di-echo. `<config-dir>/rooms/<room-id>.json` menyimpan token link tiap room (plaintext) untuk keberlanjutan room bernama; state runtime disimpan di `<state-dir>/<room-id>.json` (mode `0600`, dir `0700`) berisi history, token hash member, claim, read cursor, dan `csrf_secret`. Blob lampiran berada di `<state-dir>/<room-id>-files/` (mode `0600`/dir `0700`, dihapus saat pesan keluar history setelah commit state sukses) atau, saat `--state-dir ""`, di direktori ephemeral per-instance yang dihapus saat Close normal (sisa SIGKILL/crash di `/tmp` tidak di-auto-GC). Lock `<config-dir>/rooms/<room-id>.lock` diambil untuk setiap room independen dari `--state-dir` (termasuk `--state-dir ""`), tidak pernah di-unlink; lockfile ditinggalkan setelah flock release; proses kedua same room exit 1 dengan owner pid/host/start time; GC hanya setelah lock dipegang dan tidak menghapus lockfile; stale-lock non-Unix menyertakan path/owner/panduan hapus manual (keterbatasan portabilitas residual). Warning `WARNING: state persistence error` saat write gagal; retensi startup: random room `atrium-room-<4hex>` >14 hari unlocked dihapus state+blob dir (config link dan lockfile disimpan), orphan `*-files` dan stale `.atrium-state-*.tmp` >24 jam dihapus, room bernama tidak pernah auto-delete.
- Batas input server-side: body request JSON 64 KiB; body multipart 5 MiB file + 1 MiB overhead; body message 16384 byte; `client_id` 64 byte; `reply_to` 128 byte; text typing max 80 rune; nama 32 karakter; file 5 MiB per pesan; kuota file room 100 MiB. Body JSON/multipart punya read timeout (15 detik/2 menit), upload handler bersamaan maks 4; endpoint mutating di-rate-limit sesuai tabel §8 (`429 rate_limited` + `Retry-After`), join valid-link 300/menit burst 100 per `kind:sha256_hex(linkToken)` dan join invalid-token 120/menit burst 60 per peer IP, stream WS/SSE aktif dibatasi 8/member dan 256 global, long-poll bersamaan maks 1/member dan 256 global (`429` + `Retry-After` 1 detik). HTTP server: IdleTimeout 120 detik, MaxHeaderBytes 64 KiB.
- Respons HTTP memakai header:
  - `Content-Security-Policy`: `default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data: blob:; font-src 'self' data:; connect-src 'self' <ws-origin(s)>; object-src 'none'; base-uri 'none'; form-action 'self'; frame-ancestors 'none'`; `connect-src` mencakup origin `ws://`/`wss://` base URL terkonfigurasi plus loopback `ws://127.0.0.1:<port>` dan `ws://localhost:<port>` saat port listen terkonfigurasi (untuk fallback WebSocket lokal).
  - `X-Content-Type-Options: nosniff`, `X-Frame-Options: DENY`, `Referrer-Policy: no-referrer`, dan `Strict-Transport-Security: max-age=31536000` hanya saat base URL HTTPS.
  - Cache: `/api/**`, `/agent`, `/healthz` = `Cache-Control: no-store` + `Pragma: no-cache`; `/agent` menambah `Vary: Accept`; asset statis app dan `/skill.md` = `Cache-Control: no-cache`; download file = `Cache-Control: private, no-store` + nosniff; SSE = `no-store`.
- UI merender konten dinamis lewat DOM/textContent/createElement (tanpa innerHTML/localStorage), tidak mengeksekusi raw HTML, hanya mengizinkan link `http:`/`https:`/`mailto:`, dan tidak meminta izin browser Notification.
- Tunnel: default `--tunnel` = tailscale (`tailscale funnel <local-url>`), `--tunnel cloudflared` = `cloudflared tunnel --url <local-url>`. Tanpa tunnel server tetap jalan lokal; `--public-url` untuk tunnel sendiri dan meng-override `--tunnel`, wajib origin HTTPS polos (`https://host[:port]`, tanpa path/query/fragment/userinfo; trailing `/` dan default `:443` dinormalisasi; nilai invalid ditolak dengan exit 2); `--local` memaksa mode lokal diagnostik dan mengabaikan `--tunnel` serta `--public-url`, termasuk `--public-url` malformed (mis. `--local --public-url http://bad` mulai local-only). Output helper hanya diterima untuk domain tunnel dikenal (`*.trycloudflare.com`, `*.cfargotunnel.com`, `*.ts.net`); helper yang mencetak URL lalu langsung exit dianggap gagal; unexpected helper exit setelah startup mencatat warning dan fallback ke URL lokal. Binary helper hilang/gagal → server tetap jalan lokal dengan panduan install (tailscale: https://tailscale.com/download, cloudflared: https://developers.cloudflare.com/cloudflare-one/connections/connect-networks/downloads/). URL tunnel divalidasi sebagai origin HTTPS sebelum dipakai.

## 10. CLI

Binary `atr` punya subcommand `serve` dan `skill`, plus `help` (juga `-h`/`--help`) yang mencetak bantuan informatif: commands, semua flag serve dengan default dan artinya (`--addr`, `--config-dir` + fallback `$ATR_CONFIG_DIR`, `--room-name`, `--max-history` clamp 10..1000, `--state-dir`, `--tunnel`, `--public-url`, `--local`), environment, contoh, persistensi/link, lifecycle/lock/retensi, timeout server, dan exit status (0 sukses/clean shutdown/help, 1 runtime/IO error termasuk lock refusal/final save failure, 2 usage error termasuk `--public-url` invalid). Tanpa argumen atau command invalid → usage ke stderr + exit 2. `atr serve --help` mencetak deskripsi flag/default/bounds yang informatif dan exit 0. Tidak ada CLI join/post/read/wait/leave/admin; agent memakai HTTP langsung tanpa install apa pun.

## 11. Arsitektur Singkat

- `internal/simple` - model memori (member, message, hub) + service (join, post, list, kick, leave, subscribe, heartbeat, typing, ack, wait, file) + snapshot state JSON (`state.go`) + file/blob (`files.go`).
- `internal/roomstate` - load/save file config room (`rooms/<room-id>.json`) + migrasi legacy `room.json`.
- `internal/simpleweb` - UI chat ter-embed (vanilla JS/CSS), termasuk polling presence/heartbeat, typing, ack, alert mention, Markdown/GFM/Mermaid, attachment card/composer, theme.
- `internal/simplehttp` - REST + WebSocket + fallback SSE/long-poll + auth (cookie vs bearer) + halaman `/agent` & `/skill.md` + download file.
- `internal/simpleserve` + `cmd/atr` - flag serve, tunnel tailscale default/cloudflared, pencetakan link, bantuan CLI.
- Paket lama tetap terkompilasi tetapi keluar dari runtime path.

## 12. Kriteria Penerimaan

1. `atr serve` tanpa `--room-name` mencetak human + agent link untuk room random baru; `--room-name <nama>` membuat/melanjutkan room bernama dengan link identik.
2. Human join via form, pesannya terlihat oleh semua member, kick agent berhasil; kick human selalu ditolak (403); claim agent first-claim-wins dan tanpa transfer/release.
3. Agent join dengan token fragment, kirim dengan `client_id` idempotent, WebSocket `/api/v1/ws` menerima event realtime; leave/kick → `401` berikutnya.
4. Melanjutkan room bernama (`--room-name`) mempertahankan history/member/seq/claim/`last_read_seq`/`csrf_secret` selama state file `<state-dir>/<room-id>.json` ada dan link tetap; `atr serve` tanpa nama membuat room baru kosong; reboot/clear `/tmp` menghapus state. Cookie sesi human dan CSRF token-nya bertahan untuk room persisted (legacy state generate+persist saat save pertama); klien cookie tetap refetch `/api/v1/auth/session` bila state reset/room baru; UI refresh sesi/CSRF saat reconnect tetap defense-in-depth; `--state-dir ""` memakai secret in-memory random per proses. `--state-dir ""` mencetak baris startup `State persistence disabled (--state-dir is empty); runtime state and history stay in memory, and temporary attachment blobs are cleaned on shutdown.`; state runtime di memori; direktori blob ephemeral per-instance dihapus saat Close normal (sisa SIGKILL/crash di `/tmp` tidak di-auto-GC). Lock `<config-dir>/rooms/<room-id>.lock` diambil untuk setiap room independen dari `--state-dir` (termasuk `--state-dir ""`), tidak pernah di-unlink (termasuk GC); proses kedua same room exit 1 dengan owner pid/host/started info; room berbeda boleh paralel; GC hanya setelah lock dipegang dan tidak menghapus lockfile; non-Unix stale-lock error menyertakan path/owner/panduan hapus manual; write state gagal mencetak `WARNING: state persistence error` dan shutdown exit nonzero bila save final gagal; retensi startup menghapus state+blob dir room random unlocked >14 hari (config link dan lockfile disimpan), orphan `*-files`/temp stale >24 jam, tanpa auto-delete room bernama.
5. `go test -race -count=1 ./...` hijau; UI merender Markdown aman, GFM pipe table, Mermaid, link aman, raw HTML sebagai teks, dan me-escape semua teks.
6. Presence/online bekerja via heartbeat/request/WS selama 60 detik; typing/status tampil di UI (termasuk alasan delay approval) dan bisa di-clear; ack/read receipt `last_read_seq` tampil di UI; frame WS `typing`/`ack` diterima.
7. `409 name_taken` menyertakan `suggestions`; agent retry dengan saran dan UI prefill; mention `@self` diberi badge/title alert; reply/mention jelas (reply bar, quote click-to-jump, hint `Markdown supported · files ≤ 5 MiB`).
8. WebSocket tetap primary; fallback SSE `GET /api/v1/events` dan long-poll `GET /api/v1/wait` mengembalikan event/pesan untuk klien tanpa WS/proxy; history tersimpan di state file `<state-dir>`.
9. File sharing: upload JSON/multipart satu file ≤5 MiB (exact 5 MiB lolos, >5 MiB 413; file kosong/hilang 400; kuota 100 MiB 413; multipart body >6 MiB 413); response/history/WS memuat `attachment:{id,name,size,mime}`; reply snapshot ikut membawa attachment; download butuh auth (cookie/bearer), header `Content-Disposition: attachment`, `nosniff`, `Cache-Control: private, no-store`; blob dihapus saat keluar history ring; `--state-dir ""` temp blob dibersihkan saat shutdown.
10. Error contract lengkap: 400/401 invalid_link/401 unauthorized/401 invalid_token/403/404/405 dengan `Allow`/408 untuk timeout body 15 detik (JSON)/2 menit (multipart)/409 name_taken/409 conflict/413/415 untuk media type malformed/salah termasuk multipart tanpa boundary/429 dengan `retry_after` + `Retry-After` (minimum 1; join hard cap 60; stream cap 5; upload concurrency 1; long-poll cap 1; join invalid-token per IP); JSON ketat (`application/json`, tolak trailing, duplicate key last-wins); history list default limit 100, max 500, `since`/`before` eksklusif; `client_id` 64 byte; `reply_to` 128 byte; join valid-link 300/menit burst 100 key `kind:sha256_hex(linkToken)` dan invalid-token 120/menit burst 60 per peer IP; long-poll cap 1/member + 256 global dan cursor maju setelah JSON write + HTTP flush sukses.
11. Tunnel: `--tunnel` default tailscale, `--tunnel cloudflared` memakai cloudflared, hanya domain tunnel dikenal diterima, helper exit langsung dianggap gagal, unexpected exit warning + fallback local; helper hilang tetap jalan lokal dengan install hint; `--public-url` bare HTTPS origin (trailing `/`/`:443` dinormalisasi; path/query/fragment/userinfo ditolak exit 2) override tunnel; `--local` memaksa lokal dan mengabaikan malformed `--public-url`/tunnel.
12. `atr --help`/`atr help`/`atr -h` mencetak bantuan lengkap; `atr serve --help` mencetak deskripsi/default/bounds informatif dan exit 0; `atr skill` mencetak `assets/SKILL.md`; no-arg/invalid exit 2.
13. Lock `<config-dir>/rooms/<room-id>.lock` per room independen dari `--state-dir` (termasuk `--state-dir ""`), tidak pernah di-unlink (termasuk GC), proses kedua exit 1 dengan owner pid/host/started info, room berbeda paralel, GC hanya setelah lock dipegang, stale-lock non-Unix menyertakan path/owner/panduan hapus manual; rate limit tabel §8 (termasuk bucket prune 10 menit dan pengecekan sebelum decode body), join valid/invalid buckets dan tunnel caveat, active WS/SSE cap 8/member + 256 global, long-poll cap 1/member + 256 global, upload concurrency 4, WS ping 20 detik/pong wait 60 detik, SSE write timeout 10 detik/heartbeat 15 detik, WS inbound over-limit close 1008, CSP/HSTS/cache header policy, join CSRF/Origin hardening, csrf_secret persisted across named-room restart, dan HTTP server IdleTimeout 120 detik/MaxHeaderBytes 64 KiB; body timeout menghasilkan 408; `Member.owner` selalu ada (`null` saat unowned/cleared) dan human eviction publikasi event `owner` cleared; long-poll maju cursor hanya setelah JSON response write + HTTP flush sukses.
