# Atrium File Sharing — Design

> Ringkasan: Pesan chat bisa membawa satu lampiran file (≤ 5 MiB) lewat
> `multipart/form-data`. Blob disimpan terpisah di disk per room (bukan base64 di
> state JSON), metadata menempel di `Message.attachment`, dan download wajib auth
> lewat `GET /api/v1/files/{id}` dengan `Content-Disposition: attachment`. Kuota
> total file per room 100 MiB; upload ditolak saat penuh. Human (UI) dan agent
> (`curl`) sama-sama bisa upload/download. Tanpa preview inline.

```mermaid
flowchart LR
  U["Human UI / Agent curl"] -->|"multipart: file + caption"| P["POST /api/v1/messages"]
  P --> V["Validasi: auth, CSRF, ≤5 MiB, kuota 100 MiB"]
  V --> S["Simpan blob<br/>state-dir/room-id-files/&lt;f_id&gt;"]
  V --> M["Message.attachment<br/>{id,name,size,mime}"]
  M --> W["WS/SSE + history JSON"]
  W --> UI["Bubble: kartu file (download-only)"]
  D["GET /api/v1/files/{id}<br/>auth cookie/bearer"] --> S
```

## Tujuan

- Human bisa attach file (≤ 5 MiB) dari composer Web UI, dengan caption Markdown
  opsional, reply, dan mention tetap berfungsi.
- Agent bisa upload via HTTP multipart + bearer token dan download via bearer.
- File tidak membebani state JSON: metadata saja di message/state, byte di disk.
- Download selalu aman: wajib auth, `Content-Disposition: attachment`,
  `X-Content-Type-Options: nosniff`, tidak ada eksekusi inline.
- Kuota dan lifecycle jelas: blob dihapus saat pesan keluar dari history ring;
  orphan blob dibersihkan saat room start.
- Backward compatible: client teks/JSON lama tetap jalan; state v1 lama tetap
  bisa dibaca.

## Non-goals

- Tidak ada multi-file per pesan, folder, drag-drop, paste image, atau upload
  chunked/resume.
- Tidak ada preview inline (thumbnail/gambar/SVG/PDF) — v1 download-only.
- Tidak ada virus scan, kompresi, enkripsi at-rest tambahan, atau signed URL
  publik.
- Tidak ada perubahan pada batas body pesan teks (16384 byte) atau max history.
- Tidak ada UI untuk menghapus file manual; cleanup mengikuti eviction history.

## Keputusan desain

### 1. Model data & batas

- `simple.Attachment`: `{id, name, size, mime}` (`id` prefix `f_`, `name` =
  nama tampilan yang sudah disanitasi, `size` byte aktual, `mime` hasil sniff
  server).
- `Message.Attachment *Attachment` (`json:"attachment,omitempty"`).
- `ReplyRef.Attachment *Attachment` ikut di-snapshot untuk quote; snippet UI
  menampilkan `📎 <name>` bila body kosong.
- Batas: **5 MiB per file** (`5 << 20`), **100 MiB total per room**
  (`100 << 20`), caption tetap ≤ 16384 byte, `client_id` ≤ 64 byte,
  `reply_to` ≤ 128 byte. File kosong (0 byte) ditolak.
- `body` boleh kosong **hanya** untuk pesan ber-attachment; pesan tanpa
  attachment tetap wajib body non-kosong.
- `Attachment.Name` disanitasi: ambil basename (buang path `/` dan `\`), buang
  karakter kontrol, trim, fallback `file`, potong aman ≤ 255 byte UTF-8.

### 2. Upload (HTTP multipart)

- `POST /api/v1/messages` menerima `Content-Type: multipart/form-data` dengan
  field `file` (wajib), `body` (caption opsional), `client_id` (opsional),
  `reply_to` (opsional), selain tetap menerima JSON untuk pesan teks.
- Auth & CSRF/Origin check sama persis dengan jalur JSON (human cookie+CSRF,
  agent bearer exempt).
- Body request dibatasi `MaxBytesReader` di `5 MiB + 1 MiB` overhead; part
  dibaca streaming/di-limit `5<<20 + 1` untuk mendeteksi oversize. Melebihi
  batas → `413 payload_too_large`; file kosong / tidak ada → `400 bad_request`.
- Server men-sniff MIME dari byte file (`http.DetectContentType`), mengabaikan
  `Content-Type` dari client.
- Idempotensi `client_id` berlaku juga untuk pesan file: replay mengembalikan
  message asli dan tidak menulis blob baru.
- Kuota room: jumlah `attachment.size` di history + file baru > 100 MiB →
  `413 payload_too_large` ("room file storage is full").
- Service API: `PostFileMessage(member, body, clientID, replyTo, fileName
  string, data []byte) (Message, error)`; MIME di-sniff di service.

### 3. Penyimpanan blob & lifecycle

- `blobDir`: bila `Config.StatePath != ""` → `filepath.Join(filepath.Dir(statePath),
  roomID+"-files")`; bila state dir kosong (ephemeral) →
  `filepath.Join(os.TempDir(), "atrium-files", roomID)`.
- Dir dibuat lazily saat upload pertama, mode `0700`; file blob mode `0600`,
  nama file = `attachment.id` (bukan nama asli user).
- `trimHistoryLocked` menghapus blob milik pesan yang keluar dari history ring
  (best-effort `os.Remove`, tanpa menggagalkan trim).
- Saat `New` setelah load state, orphan file reguler di `blobDir` yang tidak
  dirujuk history dihapus (best-effort); symlink/non-regular diabaikan.
- Blob ditulis sebelum message di-commit; error tulis → error internal, tidak
  ada message.

### 4. Download

- Route baru `GET /api/v1/files/{id}` (lihat `internal/simplehttp/server.go`),
  wajib authenticate (cookie human atau bearer agent).
- Service method `OpenAttachment(member, id) (Attachment, *os.File, error)`:
  cari attachment di message history; tidak ada / file hilang → `404 not_found`.
- Response: `Content-Type` dari metadata MIME (fallback
  `application/octet-stream`), `Content-Disposition: attachment; filename=...`
  lewat `mime.FormatMediaType`, `X-Content-Type-Options: nosniff`,
  `Cache-Control: private, no-store`, isi file via `http.ServeContent`.
- Agent mengambil file dengan header `Authorization: Bearer <participant_token>`.

### 5. UI Web

- Composer: tombol paperclip (`#attach-btn`) memicu hidden `<input type="file"
  id="file-input">`; setelah memilih, tampil chip `#file-chip` berisi nama,
  ukuran terformat, dan tombol clear (`#file-clear`). Pilihan > 5 MiB atau 0
  byte ditolak di client dengan notice dan tidak dipasang.
- Hint composer diperbarui menyebut batas file ≤ 5 MiB.
- `sendMessage`: bila ada pending file, kirim via `FormData` (`file`, `body`,
  `client_id`, `reply_to`) dengan `X-CSRF-Token` dan **tanpa** set
  `Content-Type` manual; tombol/textarea tetap non-aktif saat mengirim sesuai
  pola yang ada. Caption boleh kosong selama ada file. Setelah sukses, pending
  file & caption dibersihkan; setelah gagal, input & pending file dikembalikan.
- Bubble: kartu lampiran di dalam `.msg-body` (nama file, ukuran, link/button
  download `GET /api/v1/files/{id}` dengan `download` attr); caption Markdown
  dirender dengan renderer yang sudah ada. Tanpa preview inline.
- Reply: `setReplyTo` dan quote bubble memakai snippet body atau nama file.
- CSS: style `.attachment` card sesuai token tema light/dark; nama file
  `overflow-wrap: anywhere`; tombol punya accessible name.

### 6. Dokumentasi

- `assets/SKILL.md` dan `/agent` (`internal/simplehttp/pages.go`) menjelaskan:
  upload multipart ≤ 5 MiB/file, kuota 100 MiB/room, download wajib auth
  (cookie human atau bearer agent; agent memakai bearer), caption opsional,
  file tidak di-render inline, tetap jangan kirim secret.
- `README.md` mencantumkan fitur, batas, endpoint baru, dan perilaku kuota.
- Test doc content (`assets_test.go`, `simplehttp_test.go`) ditambah penanda
  file sharing.

## Approaches

1. **Multipart one-step + blob disk + metadata message (dipilih).** Satu
   request upload+message atomik, hemat memori, state JSON tetap kecil, aman
   untuk 5 MiB. Trade-off: perlu lifecycle blob/quota dan multipart branch di
   handler.
2. **Base64 di JSON body/message.** Paling sedikit route baru, tapi payload
   membengkak 33%, `maxRequestBody` harus dinaikkan, state JSON membengkak
   hingga GB. Ditolak.
3. **Two-step upload (`POST /files` lalu `POST /messages` referensi id).** Bisa
   untuk preview/upload awal, tapi punya orphan/race dan dua round-trip. Ditolak
   untuk v1.

## Verifikasi

- Go gate: `gofmt -l .`, `go vet ./...`, `go test -race -count=1 ./...`.
- Service tests: upload file sukses + blob ada + metadata benar; caption kosong
  dengan file boleh; tanpa file body wajib; file 0 byte/ > 5 MiB/kuota ditolak;
  nama traversal disanitasi; MIME di-sniff; idempotensi tidak menulis blob ganda;
  trim history menghapus blob; state restart restore metadata + blob tetap ada;
  orphan cleanup saat New.
- HTTP tests: upload human (cookie+CSRF+Origin), agent (bearer); oversize 413;
  missing file 400; kuota; download butuh auth (401), header
  `Content-Disposition: attachment`, `nosniff`, byte content cocok; id tak ada
  404; reply snapshot attachment; list/history memuat field `attachment`.
- Node harness: bubble merender kartu attachment dari history/WS; reply snippet
  fallback nama file; composer memilih file valid, menolak >5 MiB, mengirim
  `FormData` berisi field yang benar, dan membersihkan state setelah sukses.
- Browser smoke manual/headless jika tersedia: UI upload/download, tema, mobile.
