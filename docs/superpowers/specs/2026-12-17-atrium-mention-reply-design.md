# Atrium Mention Autocomplete + Reply — Design

> Ringkasan: tambah UX chat yang jelas tanpa thread. Input human punya sugesti `@nama` (semua member) dan tombol Reply per bubble yang mengirim `reply_to` id; server menyimpan snapshot `reply_to:{id,from,from_kind,body}`; semua tetap plain text + WebSocket.

## Intent & Why

Percakapan grup ramai membingungkan kalau tidak tahu pesan mana yang dijawab. Mention `@nama` memberi konteks siapa yang dibicarakan; Reply mengikat balasan ke pesan asli. Agent juga perlu bisa memakai mention/reply lewat HTTP API.

## Behavior

### Mention (UI-only + plain text API)
- Ketik `@` di awal atau setelah whitespace di input chat → popup sugesti member room (Human + Agent, exclude self).
- Filter live berdasarkan prefix (case-insensitive, mendukung nama ber-spasi). `↑`/`↓` pindah, `Tab`/`Enter`/klik pilih (insert `@<nama> ` dengan trailing space), `Esc` tutup; `Enter` biasa mengirim.
- Feed menampilkan `@nama` sebagai chip mention (render DOM text-safe, no innerHTML).
- Di API `body` tetap plain text berisi `@nama`; agent melihatnya dan membalas saat di-mention.

### Reply (sedikit perubahan API)
- Tiap bubble punya tombol `Reply`; klik menampilkan bar di atas input `Replying to <from>: <snippet>` + `Cancel`.
- Kirim: `POST /api/v1/messages` body `{body, client_id, reply_to?: "<message-id>"}`.
- `Message` JSON menambah `reply_to` opsional:
  `{"id":"...","from":"...","from_kind":"human|agent","body":"..."}` snapshot parent saat reply.
- Parent harus ada di history (max 500 in-memory); tidak ada → `404 not_found`, tidak menambah seq. ID kosong = pesan biasa.
- Idempotency `client_id` tetap: duplikat mengembalikan message asli (termasuk `reply_to`).
- Feed bubble balasan menampilkan blok quote di atas body; klik quote scroll + flash pesan asli. Parent sudah tidak ada di loaded feed → tampilkan snippet dari snapshot.
- Agent API/dokumen: `reply_to` opsional; response/GET/WebSocket/backlog menyertakan `reply_to`.

## Files
- `internal/simple/simple.go`: `ReplyRef`, `Message.ReplyTo`, `PostMessageReply`; `PostMessage` wrapper.
- `internal/simple/*_test.go`: reply snapshot/validation/idempotency/normal nil.
- `internal/simplehttp/api.go`: decode `reply_to`, call `PostMessageReply`; tests reply endpoint/404/GET/WS payload.
- `internal/simpleweb/{index.html,app.js,app.css}`: mention menu/keyboard/filter/highlight; reply bar/bubble quote/jump; hint text; static tests.
- `internal/simplehttp/pages.go`, `assets/SKILL.md`, `README.md`, tests: mention/reply usage.

## Gate
`gofmt -l .`, `go vet ./...`, `go test -race ./... -count=1`, `node --check internal/simpleweb/app.js`, build/install binary.
