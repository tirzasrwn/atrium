# Atrium /tmp State Persistence — Design

> Ringkasan: state runtime Atrium (history, seq, member, token hash, owner claim, last_read_seq, delivery cursor) disimpan atomik ke `/tmp/atrium/<room-id>.json` (file 0600, dir 0700) dan dimuat saat `atr serve` start. Link tetap di `room.json`. Reboot atau pembersihan `/tmp` menghapus state.

## Scope

- `internal/simple`: `Config.StatePath` opsional; load di `New`; save atomik pada mutasi penting (join, post message, kick, leave, claim, ack) dan saat `Close`; rebuild `names`, `tokens`, `idempotency` dari snapshot.
- `internal/simpleserve`: flag `--state-dir` default `/tmp/atrium`; path `<state-dir>/<room-id>.json`; `--state-dir ""` menonaktifkan persistence.
- Tidak menyimpan typing indicator; heartbeat/online dihitung ulang dari `last_seen` yang tersimpan.
- Load state corrupt/room-id mismatch → error startup (fail closed), bukan diam-diam menghapus.
- State file: JSON versioned, ditulis via temp+rename, mode 0600, dir 0700, symlink ditolak.

## Docs

- Update README, PRD-v1-simple, `assets/SKILL.md`, `/agent`, `DESIGN.md` (hapus klaim "in-memory only / clears on restart"; jelaskan `/tmp/atrium/<room-id>.json`, reboot clears, `--state-dir ""` untuk ephemeral).

## Verifikasi

- Test `internal/simple`: round-trip restart (history, seq, member, token, owner, last_read_seq, idempotency), leave/kick persistence, file perms, missing file, corrupt/mismatch error, `--state-dir` wiring.
- `gofmt`, `go vet`, `go test -race ./...`.
