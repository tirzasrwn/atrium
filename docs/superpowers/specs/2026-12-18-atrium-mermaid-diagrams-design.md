# Atrium Mermaid Diagrams — Design

> Ringkasan: Atrium mendukung blok ```` ```mermaid ```` di pesan chat dan merender diagram inline di Web UI human. Diagram memakai library Mermaid client-side yang di-embed di binary (tanpa CDN), ikut tema Catppuccin Latte/Macchiato, bisa diklik untuk modal fullscreen dengan zoom dan source, dan fallback ke code block kalau gagal. Tanpa export.

```mermaid
flowchart LR
  P["Pesan berisi ```mermaid"] --> UI["UI parse blok fence"]
  UI --> T["Teks + mention biasa"]
  UI --> D["Diagram Mermaid"]
  D -->|"render OK"| S["SVG inline di bubble"]
  S --> M["Klik: modal fullscreen + zoom"]
  S --> C["Source toggle"]
  D -->|"gagal"| F["Fallback code block + error"]
```

## Tujuan

- Human bisa memahami diagram visual langsung di bubble chat.
- Agent dan human sama-sama bisa mengirim blok ```` ```mermaid ````; agent tetap membaca teks mentah lewat API.
- Tetap single Go binary, offline-friendly, tanpa CDN/script eksternal.
- Diagram mengikuti tema aktif (Latte untuk light, Macchiato untuk dark).
- Interaksi: klik diagram membuka modal fullscreen dengan zoom +/-, reset, dan tombol source; tanpa export.

## Non-goals

- Tidak ada export PNG/SVG/Markdown.
- Tidak ada server-side rendering (tidak butuh Node/Chromium saat runtime).
- Tidak ada editor diagram atau syntax highlighting di dalam code block.
- Tidak ada dukungan markdown lain di luar fence `mermaid`; teks lain tetap plain text + mention.
- Tidak mengubah format pesan di server: body tetap plain text dan history menyimpan source Mermaid.

## Keputusan desain

### 1. Sintaks pesan

- Fence ```` ```mermaid ... ``` ```` (case-insensitive untuk kata `mermaid`) di dalam body pesan.
- Satu pesan boleh berisi teks biasa, mention, dan satu atau lebih blok Mermaid.
- Teks di luar fence dirender seperti sekarang (`appendBodyWithMentions`), mention tetap di-highlight.
- Fence yang tidak ditutup diperlakukan sebagai teks biasa.
- Source Mermaid disimpan apa adanya di history; reload/reconnect me-render ulang dari source.

### 2. Asset library

- Bundle Mermaid versi pinned (client-side) menjadi satu file IIFE `app-mermaid.js`, di-embed di `internal/simpleweb` dan disajikan di `/app-mermaid.js`.
- Lazy-load: script baru dimuat saat pertama kali ada pesan dengan blok Mermaid, supaya room teks biasa tidak men-download library.
- Kalau script gagal dimuat, tampilkan fallback code block + pesan singkat.
- Binary bertambah sekitar ukuran bundle Mermaid; ini diterima sebagai trade-off single binary/offline.

### 3. Rendering & keamanan

- Mermaid diinisialisasi dengan `startOnLoad: false`, `securityLevel: "strict"`, dan konfigurasi tanpa link/click callback berbahaya.
- SVG hasil render dimasukkan ke DOM lewat `DOMParser` + `importNode` (bukan `innerHTML` di `app.js`), sehingga tes forbidden-pattern tetap ketat untuk kode aplikasi.
- Render async per blok; error parse/render ditangkap dan ditampilkan sebagai fallback code block + error singkat, tidak melempar ke event handler.
- Batas jumlah/ukuran diagram mengikuti batas body pesan; tidak ada request jaringan tambahan saat render.
- Diagram memakai `aria-label`/figure semantics; tombol interaksi punya accessible name.

### 4. Tema

- Mermaid memakai `theme: "base"` dengan `themeVariables` yang dipetakan ke token Catppuccin Latte/Macchiato (background transparan/sesuai bubble, text, line, primary, error, dll).
- Saat toggle tema, diagram yang sudah dirender di-render ulang dari source yang di-cache; kalau sedang di modal, modal ikut update.
- Kontras teks/edge diagram dicek terhadap bubble di kedua tema.

### 5. Interaksi

- Klik diagram membuka `<dialog>` modal fullscreen (atau fallback overlay) berisi diagram yang bisa di-zoom.
- Kontrol modal: zoom in, zoom out, reset zoom, toggle Source, Close; Escape menutup; fokus kembali ke pemicu setelah close.
- Tombol Source di bubble/modal menampilkan source Mermaid (read-only).
- Tanpa tombol export.

### 6. Batas pesan

- Naikkan `maxBodyBytes` dari 4096 menjadi **16384 byte** supaya diagram Mermaid yang wajar muat.
- Update UI hint, README, PRD, `assets/SKILL.md`, dan `/agent` agar menyebut batas baru dan dukungan blok `mermaid`.
- Ini adalah perubahan kontrak API; klien lama yang mengirim ≤4096 byte tetap kompatibel.

### 7. Dokumentasi agent

- `/agent` dan `assets/SKILL.md` menjelaskan: agent boleh mengirim blok ```` ```mermaid ```` untuk diagram; agent membaca source mentah di API, human melihat diagram; tetap plain text/aman (tidak ada eksekusi).
- README dan PRD-v1-simple mencatat fitur dan batas baru.

## Approaches

1. **Client-side Mermaid di-embed (dipilih).** Offline, single binary, cepat di local/tunnel, bisa theme-aware. Trade-off: bundle JS besar (~beberapa MB), perlu konfigurasi keamanan Mermaid dan tes browser.
2. **Server-side render SVG.** Menghindari JS di browser, tapi butuh Node/Chromium di runtime, memperberat binary/deploy, dan menyulitkan theme switching. Ditolak.
3. **Renderer Mermaid subset sendiri.** Tidak realistis untuk sintaks Mermaid lengkap dan maintenance tinggi. Ditolak.

## Verifikasi

- Go: `gofmt -l .`, `go vet ./...`, `go test -race ./... -count=1`; tes asset embed + route `/app-mermaid.js` + batas 16384.
- JS harness: parsing fence (teks + beberapa diagram + fence tak tertutup), fallback error, lazy-load behavior dengan mock Mermaid.
- Browser headless (light/dark/mobile): diagram tampil, toggle tema me-render ulang, modal zoom/source/Escape/focus, fallback diagram invalid, tidak ada horizontal overflow, tidak ada console error tak terduga.
- Antislop Delivery Gate untuk perubahan UI (fokus pada state, aksesibilitas, tema, dan interaksi).
