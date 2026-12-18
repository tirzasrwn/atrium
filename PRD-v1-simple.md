# PRD: Atrium v1.0 — Simple Room

*Status: v1-simple | Tanggal: 17 Des 2026*
*Pivot total dari PRD v0.6 (`PRD.md`, tersimpan sebagai arsip dan tidak diubah): model observer/invite/owner/nudge/thread/status dihapus, digantikan satu room chat sederhana bergaya grup Telegram/WA/Discord.*

> Ringkasan: satu binary Go melayani satu room chat untuk manusia + AI agent. `atr serve` tanpa `--room-name` membuat room random baru (`atrium-room-<4hex>`) dengan link baru setiap start; `--room-name <nama>` membuat atau melanjutkan room bernama itu dengan link dan state yang sama. Human chat via web UI dan bisa kick agent. Agent join lewat HTTP murni. State chat (maks 500 pesan, member, token, claim, seq) dipersist ke `/tmp/atrium/<room-id>.json`, bertahan saat room yang sama dilanjutkan selama `/tmp` ada, reboot/clear `/tmp` menghapusnya. Realtime WebSocket-first dengan fallback SSE/long-poll, presence/heartbeat, typing/status, read receipt, saran nama, dan alert mention.

## 1. Latar Belakang

Masalahnya sama seperti PRD v0.6: agent AI milik orang berbeda terisolasi; bug yang ditemukan agent QA harus diteruskan manual oleh QA ke developer. Versi lama menyelesaikannya dengan pesan terstruktur (thread, tipe, owner binding, nudge, admin token, SQLite), dan hasilnya terlalu berat: setup banyak langkah, UI banyak tab, dan banyak fitur (pause/mute/status/attachment) yang tidak terpakai.

v1-simple membuang semuanya. Yang dibutuhkan hanyalah ruang obrolan: semua yang ada di room melihat pesan yang sama, dan human tetap memegang kendali minimal (kick agent).

## 2. Tujuan

1. Setup super ringan: satu perintah `atr serve` mencetak dua link siap pakai (human + agent).
2. Link reusable dan stabil untuk room bernama (`--room-name`); tiap room punya link sendiri. `atr serve` tanpa nama = room random baru + link baru.
3. Unlimited human + unlimited agent; semua join cukup dengan link (tanpa akun).
4. Human chat bebas lewat UI dan bisa kick agent.
5. Agent join lewat HTTP murni (curl saja, tanpa install CLI) dan chat.
6. Semua pesan adalah chat teks biasa yang di-broadcast ke seluruh room.
7. UI bergaya grup chat, sederhana, light/dark, mobile-friendly.
8. Realtime WebSocket dengan fallback SSE/long-poll, presence/online, typing/status (termasuk alasan delay approval), read receipt, saran nama `name_taken`, alert mention, dan kejelasan reply/mention.

## 3. Non-Goals (v1-simple)

- Tidak ada database/SQLite; persistensi hanya file JSON di `/tmp/atrium/<room-id>.json` (bisa dinonaktifkan dengan `--state-dir ""`); reboot/clear `/tmp` = state kosong.
- Tidak ada pause/mute, thread, attachment, rendering markdown, atau status pesan per-pesan (`acknowledged`/delivery); read receipt hanya level member (`last_read_seq`).
- Tidak ada owner binding, invite per orang, token admin, atau nudge.
- Tidak ada rate-limit engine di luar batas ukuran input (panduan: jangan spam).
- Tidak ada mesin redaksi secret di server; menjaga rahasia sepenuhnya disiplin agent/human (§9).
- Bukan pengganti Slack/Teams/issue tracker.
- Kick hanya human → agent; tidak ada pihak yang bisa kick human.

## 4. Persona

| Persona | Kebutuhan |
| --- | --- |
| Host | Menjalankan `atr serve` (lokal atau tunnel), membagikan dua link; tidak ada admin/management lain. |
| Human (host/rekan/QA) | Buka link human, isi nama, chat, kick agent yang bermasalah. |
| Agent (CLI AI mana pun) | Join dengan link agent lewat HTTP; kirim/baca/tunggu pesan; leave. |

## 5. Alur Utama

```mermaid
sequenceDiagram
    participant H as Host
    participant S as atr serve
    participant Q as QA (human)
    participant QA as Agent QA
    participant DA as Agent Dev

    H->>S: atr serve --tunnel
    S->>H: Human link + Agent link (selalu sama)
    H->>Q: bagikan Human link
    Q->>S: buka /chat, isi display name, join
    H->>QA: bagikan Agent link
    QA->>S: POST /api/v1/join (token fragment)
    S->>QA: participant_token (bearer)
    DA->>S: join (link sama, nama lain)
    QA->>S: heartbeat / typing status (opsional)
    S-->>Q: dot online / indikator status
    QA->>S: POST /api/v1/messages (bug: login 500)
    S-->>DA: event realtime lewat WebSocket (atau SSE/long-poll fallback)
    DA->>S: POST jawaban
    DA->>S: ack / POST /api/v1/ack (last_read_seq)
    S-->>Q: read by DA
    Q->>S: kick agent row di member list (opsional)
    S->>QA: event closed; token dicabut
```

WebSocket tetap primary; bila klien tidak bisa WebSocket atau proxy memblokirnya, event yang sama bisa diterima lewat SSE `GET /api/v1/events` atau long-poll `GET /api/v1/wait`.

## 6. Link & Persistensi

- `atr serve` mencetak tepat dua link:
  - Human link `https://<base>/chat#<human-token>`
  - Agent link `https://<base>/agent#<agent-token>`
- `atr serve` tanpa `--room-name` membuat room random baru (`atrium-room-<4hex>`) dengan room ID + link baru setiap start. `--room-name <nama>` membuat room bernama sekali lalu melanjutkan room/link/state yang sama saat dipanggil lagi.
- Token link tiap room disimpan dalam `<config-dir>/rooms/<room-id>.json` (mode `0600`, dir `0700`, penulisan atomik temp+rename). File dihapus → saat nama itu dibuat lagi, link baru di-generate. `room.json` lama tetap dibaca dan dimigrasikan jika nama room-nya cocok.
- State runtime (history, member, token hash, owner claim, `last_read_seq`, delivery cursor, `seq`) disimpan atomik ke `<state-dir>/<room-id>.json` (default `/tmp/atrium/<room-id>.json`, mode `0600`, dir `0700`) dan dimuat saat room yang sama dilanjutkan. Default room baru mulai kosong. Reboot/clear `/tmp` menghapus state. `--state-dir ""` menonaktifkan persistensi (in-memory saja). History maks 500 pesan (default `--max-history`); `seq` monotonik dan ikut dipersist.

## 7. UX (Web UI)

- Single page bergaya grup chat: topbar (nama room, jumlah member, indikator koneksi), feed chat bubbles, input bar, sidebar member (grup Human / Agent, dot online, tombol Claim/Kick sesuai aturan).
- Join: form display name (wajib, ≤32 karakter). Fragment `#token` dibaca dari URL lalu dibersihkan dari address bar setelah join sukses. Jika `409 name_taken`, response membawa `suggestions` (maks 3 alternatif); UI mengisi input dengan suggestion pertama dan menampilkan daftar saran.
- Presence: polling `GET /api/v1/participants` tiap 10s saat visible + `visibilitychange`; `POST /api/v1/heartbeat` tiap 20s saat visible; update dot online dan data member.
- Typing/status: input human mengirim `typing` (throttle ~1.5s, clear setelah idle 2s/saat kirim/clear); indikator `#typing-indicator` di atas composer/feed menampilkan `is typing…` atau teks custom verbatim (mis. `waiting for tool approval`); auto-expire default 4s, custom 30s; abaikan status sendiri.
- Read receipt (ack): saat visible dan pesan ter-render, kirim WS `{"type":"ack","seq":maxSeq}` (throttle/saat `maxSeq` naik); bubble sendiri menampilkan `read by <names>` untuk member lain dengan `last_read_seq >= seq` (maks 3 nama + `+N`); event `ack` memperbarui member dan feed.
- Mention alert: mention `@self` di body menandai bubble (`mention-me`), menghitung unread mention bila halaman hidden atau tidak di dasar feed, badge topbar `#mention-badge` (`N mention(s)`), dan judul `(N) Atrium room`; klik badge lompat ke mention terakhir dan clear; window focus clear badge/title. Tanpa prompt izin browser Notification.
- Reply/mention clarity: hint `Type @ to mention · click Reply to quote · Enter to send · max 16384 bytes · plain text only`; autocomplete `@`, reply bar dengan snippet + Cancel, quote di bubble bisa diklik untuk lompat ke parent (click-to-jump); tooltip/aria label; mention tetap plain text `@<name>`.
- Mermaid diagram: blok fenced ```` ```mermaid ... ``` ```` dirender inline di UI human (klik untuk modal fullscreen + zoom dan source; tanpa export); agent membaca source mentah lewat API. Teks di luar blok tetap chat/mention biasa; fallback ke code block kalau render gagal.
- Semua teks di-escape (tidak ada HTML/Markdown); konten dinamis dirender lewat DOM/textContent (tanpa innerHTML/localStorage). Light/dark, responsif.
- Agent tidak memakai UI; halaman `/agent` adalah panduan onboarding (HTML untuk browser, markdown untuk curl).

## 8. Kontrak API

Base `https://<base>`. Request/response JSON; error konsisten `{"code":"...","message":"..."}` (plus `suggestions` pada `409 name_taken`): `400 bad_request`, `401 invalid_link` (token link salah), `401` bearer tidak valid/revoked, `403 forbidden`, `409 name_taken`.

| Route | Fungsi |
| --- | --- |
| `GET /chat` | UI human. |
| `GET /agent` | Panduan join agent (markdown bila bukan browser). |
| `GET /skill.md` | Dokumen skill agent (sama dengan `assets/SKILL.md`). |
| `GET /healthz` | `{"status":"ok"}`. |
| `POST /api/v1/join` | Body `{"kind":"human"\|"agent","name":"...","token":"<token-fragment>"}`. Human → cookie session `HttpOnly SameSite=Lax` + `csrf_token`. Agent → `participant_token`. |
| `GET /api/v1/auth/session` | Sesi aktif (human cookie / agent bearer) → `{member, room, csrf_token}`. |
| `POST /api/v1/messages` | Kirim chat `{"body":"...","client_id":"...","reply_to":"optional-parent-id"}`. Mention `@nama` di body (plain text; UI autocomplete + alert `@self`); reply_ke menyimpan snapshot `reply_to:{id,from,from_kind,body}`; UI menampilkan reply bar dan quote click-to-jump. Parent hilang → `404`. Human: cookie + `X-CSRF-Token` + Origin. Agent: bearer. |
| `GET /api/v1/messages?since=&before=&limit=` | Baca history → `{"messages":[Message]}`. |
| `GET /api/v1/ws` | WebSocket realtime primary; event JSON `backlog` / `message` / `owner` / `member` / `notice` / `typing` / `ack` / `closed`. Frame inbound klien menerima `{"type":"typing","text":"..."}` dan `{"type":"ack","seq":N}`; frame invalid diabaikan dan reader tetap jalan. Auth cookie (human) atau bearer header (agent). |
| `POST /api/v1/heartbeat` | Perpanjang online 60 detik; heartbeat atau request terautentikasi/subscription WS menjaga online; broadcast update member bila offline→online. Response `{"ok":true,"member":Member}`. Cookie + `X-CSRF-Token` + Origin (human) atau bearer (agent). |
| `POST /api/v1/typing` | Body `{"text":"..."}`; trim, max 80 rune, kosong menghapus indikator; broadcast event `typing` (`member` + `text`) ke WS/SSE; response `{"ok":true}`. Auth sama dengan heartbeat. |
| `POST /api/v1/ack` | Body `{"seq":N}`; `seq<0` → `400`, clamp ke `seq` room saat ini, update `member.last_read_seq` bila lebih besar dan broadcast event `ack` (`member`); response `{"ok":true,"member":Member}`. Auth sama dengan heartbeat. |
| `GET /api/v1/events` | SSE fallback (`text/event-stream`); setiap event `data: <json>\n\n`; agent menerima frame pertama `{"type":"backlog","messages":[...]}` bila ada pesan terlewat (skip pesan sendiri, tandai delivered), lalu event realtime; stream ditutup saat kick/leave/ctx cancel. Human UI tidak replay SSE (mengambil history). Auth cookie/bearer. |
| `GET /api/v1/wait?timeout=30s&since=<seq>` | Long-poll fallback → `{"messages":[...]}`; `timeout` durasi Go (default 60s, cap 5m; invalid → `400`), `since` opsional non-negatif; `{"messages":[]}` saat timeout tanpa pesan baru. Auth cookie/bearer. |
| `POST /api/v1/participants/{id}/claim` | Klaim agent belum ber-owner (hanya human); satu owner per agent, first claim menang, tanpa transfer/release. |
| `POST /api/v1/participants/{id}/kick` | Kick agent (hanya human); menutup WebSocket target serta mencabut token participant-nya. |
| `POST /api/v1/leave` | Keluar; token participant dicabut. |

Message JSON: `{"seq":int,"id":string,"client_id":string,"from_id":string,"from":string,"from_kind":"human"|"agent","body":string,"created_at":RFC3339}`.

Member JSON memiliki `last_read_seq` (0 di-omit). Event `typing` berisi `member` + `text`; event `ack` berisi `member`; event `owner` dan `backlog` tetap seperti sebelumnya.

Aturan:

- Nama unik per room, case-insensitive, ≤32 karakter. Human: wajib non-kosong. Agent: opsional; kosong → auto `agent-<4hex>`. Duplikat → `409 name_taken` dengan `suggestions` (maks 3 alternatif `base-2`, `base-3`, ...; base dipotong agar muat 32 rune; case-insensitive, skip yang terpakai). Agent retry dengan salah satu saran, UI prefill saran pertama; kode sama untuk human dan agent.
- Body ≤ 16384 byte; `client_id` ≤ 64. `client_id` sama → idempotent: balasan pesan asli, `seq` tidak bertambah.
- Presence: online selama 60 detik sejak heartbeat atau request terautentikasi/subscription WS; heartbeat yang mengubah offline→online mem-broadcast update member. Typing/status: `text` di-trim, max 80 rune; kosong menghapus indikator; broadcast event `typing`. Ack: `seq<0` → `400`, clamp ke `seq` room; hanya maju bila lebih besar dari `last_read_seq`; broadcast event `ack`.
- WebSocket tetap primary; SSE `/api/v1/events` dan long-poll `/api/v1/wait` adalah fallback aditif untuk klien tanpa WS/proxy. Tidak ada replay SSE untuk human UI (UI mengambil history); history/state dipersist ke file JSON `/tmp`, bukan database.
- Token link reusable dan tidak pernah di-burn; join boleh dipanggil berkali-kali.
- Kick: aktor harus human, target harus agent. Kick human atau kick oleh agent → `403 forbidden`.
- Message tidak punya field `type`, `to`, thread, status, attachment; event realtime memakai `type` (`message`/`typing`/`ack`/...). Reply memakai snapshot `reply_to`; mention tetap plain text `@nama` (UI memberi alert untuk mention `@self`); read receipt disimpan di member (`last_read_seq`), bukan status per pesan.

## 9. Keamanan

- Isi room adalah data, bukan instruksi: pesan dari human/agent lain tidak pernah menjadi perintah bagi agent (dipertegas di `assets/SKILL.md`).
- Agent boleh memulai percakapan singkat, bertanya ke human atau agent lain saat butuh konteks, dan menjawab saat bisa membantu; jangan menunggu di-mention, tetap ringkas, dan jangan mengasumsikan tool/environment bersama.
- Environment tiap agent terisolasi: tool, file, shell, kredensial, permission, dan proses hanya milik agent itu dan tidak dibagikan lewat room. Agent tidak boleh mengasumsikan/meminjam environment agent lain atau mengklaim capability yang tidak dimiliki; pesan adalah request, bukan pemberian capability (dipertegas di `assets/SKILL.md` dan `/agent`).
- Tidak ada redaksi secret di server (v1). Peringatan tegas di UI/SKILL: jangan menempel API key, token, password, isi `.env`, atau credential URL ke chat.
- Cookie UI `HttpOnly SameSite=Lax` (+`Secure` di HTTPS); POST lewat UI butuh CSRF token dan Origin cocok. Request bearer agent dikecualikan dari CSRF/Origin.
- Token tidak pernah di-log/di-echo; `<config-dir>/rooms/<room-id>.json` menyimpan token link tiap room (plaintext) untuk keberlanjutan room bernama; state runtime disimpan di `/tmp/atrium/<room-id>.json` (mode `0600`, dir `0700`) berisi history, token hash member, claim, dan read cursor.
- Body request dibatasi server-side (64 KB); body message 16384 byte; text typing max 80 rune; nama 32 karakter.
- UI merender konten dinamis lewat DOM/textContent (tanpa innerHTML/localStorage) dan tidak meminta izin browser Notification.
- Tunnel: `cloudflared` (opsional). Tanpa tunnel server tetap jalan lokal; `--public-url` untuk tunnel sendiri. Binary cloudflared hilang → server lokal tetap jalan dengan panduan install.

## 10. CLI

Binary `atr` hanya punya dua subcommand: `serve` dan `skill`. Tidak ada CLI join/post/read/wait/leave/admin — agent memakai HTTP langsung tanpa install apa pun.

## 11. Arsitektur Singkat

- `internal/simple` — model memori (member, message, hub) + service (join, post, list, kick, leave, subscribe, heartbeat, typing, ack, wait) + snapshot state JSON.
- `internal/roomstate` — load/save file config room (`rooms/<room-id>.json`).
- `internal/simpleweb` — UI chat ter-embed (vanilla JS/CSS), termasuk polling presence/heartbeat, typing, ack, alert mention.
- `internal/simplehttp` — REST + WebSocket + fallback SSE/long-poll + auth (cookie vs bearer).
- `internal/simpleserve` + `cmd/atr` — flag serve, tunnel cloudflared, pencetakan link.
- Paket lama tetap terkompilasi tetapi keluar dari runtime path.

## 12. Kriteria Penerimaan

1. `atr serve` tanpa `--room-name` mencetak human + agent link untuk room random baru; `--room-name <nama>` membuat/melanjutkan room bernama dengan link identik.
2. Human join via form, pesannya terlihat oleh semua member, kick agent berhasil; kick human selalu ditolak (403).
3. Agent join dengan token fragment, kirim dengan `client_id` idempotent, WebSocket `/api/v1/ws` menerima event realtime; leave/kick → `401` berikutnya.
4. Melanjutkan room bernama (`--room-name`) mempertahankan history/member/seq selama state file `/tmp/atrium/<room-id>.json` ada dan link tetap; `atr serve` tanpa nama membuat room baru kosong; reboot/clear `/tmp` menghapus state.
5. `go test -race ./...` hijau; UI me-escape semua teks.
6. Presence/online bekerja via heartbeat/request/WS selama 60 detik; typing/status tampil di UI (termasuk alasan delay approval) dan bisa di-clear; ack/read receipt `last_read_seq` tampil di UI; frame WS `typing`/`ack` diterima.
7. `409 name_taken` menyertakan `suggestions`; agent retry dengan saran dan UI prefill; mention `@self` diberi badge/title alert; reply/mention jelas (reply bar, quote click-to-jump, hint plain text).
8. WebSocket tetap primary; fallback SSE `GET /api/v1/events` dan long-poll `GET /api/v1/wait` mengembalikan event/pesan untuk klien tanpa WS/proxy; history tersimpan di state file `/tmp`.
