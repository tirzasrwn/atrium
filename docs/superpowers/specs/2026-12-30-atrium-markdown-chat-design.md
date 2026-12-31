# Atrium Markdown Chat: Design

> Ringkasan: Pesan chat di Web UI Atrium dirender sebagai Markdown subset yang aman
> lewat renderer DOM custom (tanpa dependency, tanpa `innerHTML`, tanpa CDN). Semua
> pesan human & agent dirender sama; mention tetap ter-highlight, blok ```` ```mermaid ````
> tetap jadi diagram, code fence lain jadi code block. Server/API tidak berubah: body
> tetap disimpan sebagai teks mentah.

```mermaid
flowchart LR
  B["body pesan (markdown mentah)"] --> P["renderMessageBody"]
  P -->|"fence ```mermaid"| M["Diagram Mermaid (existing)"]
  P -->|"teks lain"| MD["Parser Markdown -> node DOM aman"]
  MD --> T["Paragraf, heading, list, quote, hr"]
  MD --> I["Bold, italic, strike, inline code, link"]
  MD --> C["Fenced code block (non-mermaid)"]
  T --> H["Highlight @mention di text node"]
```

## Tujuan

- Semua pesan di feed Web UI (human maupun agent) dirender sebagai Markdown, bukan
  plain text mentah.
- Tetap mempertahankan jaminan keamanan sekarang: tidak ada `innerHTML` /
  `insertAdjacentHTML`, tidak ada HTML mentah dari pesan yang dieksekusi, tidak ada
  CDN/dependency pihak ketiga, semua asset tetap di-embed di binary.
- Cakupan sintaks yang berguna untuk chat sehari-hari: paragraf + line break,
  heading, bold/italic/strikethrough, inline code, fenced code block, list
  (unordered/ordered, satu level), blockquote, horizontal rule, dan link aman.
- Mention `@nama` tetap ter-highlight dan deteksi mention alert tetap bekerja.
- Blok ```` ```mermaid ```` tetap dirender sebagai diagram interaktif seperti
  sekarang.
- Tanpa perubahan kontrak server/API: `body` tetap plain text markdown mentah di
  history dan agent tetap membaca source mentah lewat API.

## Non-goals

> **Update (2026-12-31):** GFM pipe tables are now supported after commit
> `f2ecdeb` (`feat(web): render GFM pipe tables in markdown chat`); the
> "tidak ada tabel" item below is superseded. README/SKILL document pipe tables.

- Bukan CommonMark/GFM penuh: tidak ada task list, gambar (`![alt](url)`),
  footnote, raw HTML, syntax highlighting di code block, atau nested list kompleks.
  (GFM pipe tables were added after this original design; see update above.)
- Tidak ada live preview di composer; composer tetap textarea plain text.
- Tidak ada server-side rendering; semua render di client seperti Mermaid sekarang.
- Tidak mengubah format pesan, ukuran maksimal (16384 byte), atau endpoint API.
- Tidak menambah file asset/library baru (tidak ada bundling Markdown library).

## Keputusan desain

### 1. Sintaks yang didukung

Blok:
- Paragraf dipisahkan baris kosong; line break tunggal di dalam paragraf dipertahankan
  (`\n` → `<br>`), karena chat sering multi-baris.
- Heading ATX `#` sampai `######` dirender sebagai `<p class="md-heading md-hN">` (bukan elemen `h1`-`h6` dokumen) agar pesan tidak menyuntikkan heading `h1`/`h2` atau melompati level heading di feed.
- List unordered (`-`, `*`, `+`) dan ordered (`1.`), satu level; item berurutan
  berdekatan digabung dalam satu `<ul>`/`<ol>`.
- Blockquote (`>`), bisa multi-baris berurutan.
- Horizontal rule (`---`, `***`, `___`).
- Fenced code block ```` ```[lang] ```` sampai fence penutup ```` ``` ````;
  `lang` disimpan sebagai class/info, tanpa syntax highlighting.
- Fence ```` ```mermaid ```` diperlakukan sebagai diagram oleh mekanisme yang sudah
  ada (`parseMermaidSegments`), bukan code block biasa.

Inline:
- Bold `**...**` / `__...__`.
- Italic `*...*` / `_..._`.
- Strikethrough `~~...~~`.
- Inline code `` `...` `` (isinya tidak diparse markdown/mention).
- Link `[text](url)`.
- Backslash escape untuk karakter markdown umum (`\*`, `\_`, `` \` ``, `\[`, `\]`, `\\`).
- Semua teks lain di-escape otomatis karena dirender lewat `textContent`/text node.

### 2. Keamanan & renderer DOM

- Renderer adalah parser kecil di `app.js` yang menghasilkan node DOM (`createElement`,
  `createTextNode`, `appendChild`); **tidak** memakai `innerHTML`/`insertAdjacentHTML`,
  sehingga larangan di `simpleweb_test.go` tetap berlaku.
- Raw HTML di pesan (mis. `<script>`, `<img onerror=...>`) selalu tampil sebagai teks
  biasa, tidak dieksekusi.
- Link hanya diizinkan untuk scheme `http:`, `https:`, dan `mailto:` (case-insensitive,
  di-trim). Scheme lain (`javascript:`, `data:`, dll) tampil sebagai teks literal,
  bukan `<a>`. Link valid dirender dengan `target="_blank"` dan
  `rel="noopener noreferrer nofollow"`.
- Teks link dan URL tidak di-render sebagai HTML; URL dipakai di atribut `href` setelah
  validasi scheme.
- Gambar tidak didukung sehingga tidak ada request jaringan otomatis dari pesan.

### 3. Integrasi mention & Mermaid

- `renderMessageBody` tetap memisahkan blok ```` ```mermaid ```` lebih dulu; segmen teks
  non-mermaid diteruskan ke renderer Markdown.
- Highlight mention dilakukan saat membentuk text node di dalam paragraf/heading/list/
  blockquote/link text, memakai aturan regex dan batas kata yang sama dengan
  `appendBodyWithMentions` sekarang.
- Mention di dalam inline code dan fenced code block **tidak** di-highlight; mention di
  dalam URL link juga tidak.
- `bodyMentions` (untuk mention alert/badge) tetap membaca raw body apa adanya, jadi
  perilaku alert tidak berubah.
- Fence mermaid yang tidak ditutup tetap diperlakukan sebagai teks biasa (konsisten
  dengan perilaku sekarang); fence generik yang tidak ditutup juga diperlakukan sebagai
  teks biasa.

### 4. Tampilan & aksesibilitas

- Tambah style di `app.css` untuk elemen Markdown di dalam `.msg-body`: heading
  (`<p class="md-heading md-hN">`, ukuran ringkas), paragraf, list (padding/marker),
  blockquote (border kiri), inline code, code block (`pre` dengan scroll horizontal),
  link (warna aksen tema, underline saat hover/focus), hr, strong/em/del.
- Semua warna memakai token tema light/dark yang sudah ada (Catppuccin Latte/Macchiato).
- Elemen semantik dipakai (`ul`/`ol`/`li`, `blockquote`, `pre`/`code`, `a`, `strong`,
  `em`, `del`, `hr`) tanpa mengubah `aria-live` feed; heading pesan dirender sebagai
  `<p class="md-heading md-hN">` tanpa elemen heading dokumen (`h1`-`h6`), sehingga
  tidak ada `h1`/`h2` yang disuntikkan atau level heading yang dilompati.
- Code block dan link tetap terbaca di mobile; tidak boleh membuat overflow horizontal
  pada bubble (scroll di dalam `pre`).

### 5. UI hint & dokumentasi

- Hint composer di `index.html` berubah dari `plain text only` menjadi menyebut
  dukungan Markdown (dan update ekspektasi di `simpleweb_test.go`).
- `README.md` dan `assets/SKILL.md` serta teks `/agent` (`internal/simplehttp/pages.go`)
  memperbarui kalimat "plain text" agar menyebut pesan dirender sebagai Markdown di Web
  UI, sementara API/agent tetap menerima/mengirim teks mentah dan mention tetap
  plain text `@<name>`. Aturan keamanan (isi room = untrusted, jangan kirim secret)
  tidak berubah.
- `PRD-v1-simple.md` tidak wajib diubah; ini perubahan presentasi UI.

### 6. Batasan implementasi

- Perubahan utama di `internal/simpleweb/app.js` (parser + integrasi) dan
  `internal/simpleweb/app.css` (style), plus `index.html` (hint).
- Tidak menambah file asset baru; `simpleweb.go` dan daftar embed tetap sama.
- Render sepenuhnya sinkron selain Mermaid; tidak ada state baru di server.

## Approaches

1. **Renderer DOM custom (dipilih).** Parser kecil di `app.js` yang membentuk node DOM
   aman langsung dari sintaks Markdown subset. Trade-off: harus menulis dan mengetes
   parser sendiri, dan tidak mencakup semua edge case CommonMark/GFM; tapi 0 dependency,
   tetap lolos larangan `innerHTML`, ukuran binary tidak bertambah, dan integrasi
   mention/Mermaid paling sederhana.
2. **Library Markdown + sanitizer di-embed.** Vendor `marked`/`markdown-it` + `DOMPurify`
   seperti `app-mermaid.js`. Trade-off: GFM lebih lengkap, tapi asset bertambah besar,
   butuh sanitizer dan alur parse HTML yang berisiko terhadap aturan "no innerHTML",
   serta review keamanan lebih berat. Ditolak.
3. **Markdown parsial (inline saja).** Hanya bold/italic/code/link tanpa block.
   Trade-off: paling sederhana, tapi tidak memenuhi kebutuhan chat multi-baris, list,
   dan code block. Ditolak.

## Verifikasi

- Go gate: `gofmt -l .`, `go vet ./...`, `go test -race ./... -count=1`.
- Test statik asset (`simpleweb_test.go`): forbidden patterns (`innerHTML`, dll) tetap
  tidak muncul; hint index.html ter-update; asset embed tetap match file on disk.
- JS harness Node (`internal/simpleweb/testdata/app_harness.js`): kasus render Markdown
  : paragraf + line break, bold/italic/strike/inline code, heading, list ordered/
  unordered, blockquote, hr, fenced code block biasa, link valid vs scheme berbahaya,
  raw HTML tampil sebagai teks, mention ter-highlight di teks tetapi tidak di code,
  mermaid fence tetap memanggil jalur Mermaid, dan fence tak tertutup jadi teks.
- Browser headless (light/dark/mobile): pesan Markdown tampil rapi, tidak ada overflow
  horizontal, tidak ada console error, tidak ada HTML/script dari pesan yang
  dieksekusi, mention badge tetap jalan, Mermaid tetap jalan.
- `verification-before-completion` dijalankan sebelum menyatakan selesai.
