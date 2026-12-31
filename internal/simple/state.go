package simple

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

const (
	stateVersion    = 1
	csrfSecretBytes = 32
)

var attachmentIDPattern = regexp.MustCompile(`^f_[A-Za-z0-9_-]{1,64}$`)

// flushAfterClosedCheckHook is replaceable in package tests to deterministically
// pause a non-closing flush after its initial closed check.
var flushAfterClosedCheckHook func()

type persistedMember struct {
	ID             string    `json:"id"`
	Name           string    `json:"name"`
	Kind           Kind      `json:"kind"`
	JoinedAt       time.Time `json:"joined_at"`
	TokenHash      string    `json:"token_hash"`
	LastSeen       time.Time `json:"last_seen"`
	LastReadSeq    int64     `json:"last_read_seq,omitempty"`
	DeliveryCursor int64     `json:"delivery_cursor,omitempty"`
	Owner          *Owner    `json:"owner,omitempty"`
}

type persistedState struct {
	Version    int               `json:"version"`
	RoomID     string            `json:"room_id"`
	Seq        int64             `json:"seq"`
	CSRFSecret string            `json:"csrf_secret,omitempty"`
	History    []Message         `json:"history"`
	Members    []persistedMember `json:"members"`
}

// writeStateFileFunc is replaceable in package tests for failure injection.
var writeStateFileFunc = writeStateFile

func validateAttachment(path string, a *Attachment) error {
	if a == nil {
		return nil
	}
	if !attachmentIDPattern.MatchString(a.ID) {
		return fmt.Errorf("state: invalid attachment id %q in %s", a.ID, path)
	}
	if a.Size <= 0 || a.Size > MaxFileBytes {
		return fmt.Errorf("state: invalid attachment size %d in %s", a.Size, path)
	}
	if len(a.Name) == 0 || len(a.Name) > maxFileNameBytes || sanitizeFileName(a.Name) != a.Name {
		return fmt.Errorf("state: invalid attachment name %q in %s", a.Name, path)
	}
	if len(a.MIME) == 0 || len(a.MIME) > 255 {
		return fmt.Errorf("state: invalid attachment mime in %s", path)
	}
	for _, r := range a.MIME {
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
			return fmt.Errorf("state: invalid attachment mime in %s", path)
		}
	}
	return nil
}

func validateMessage(path string, m Message, prevSeq int64) error {
	if m.Seq <= 0 || m.Seq <= prevSeq {
		return fmt.Errorf("state: history seq %d is not strictly increasing (previous %d) in %s", m.Seq, prevSeq, path)
	}
	if m.ID == "" || m.FromID == "" || m.From == "" {
		return fmt.Errorf("state: invalid history message seq %d in %s", m.Seq, path)
	}
	if m.FromKind != string(KindHuman) && m.FromKind != string(KindAgent) {
		return fmt.Errorf("state: invalid message from_kind %q in %s", m.FromKind, path)
	}
	if len(m.Body) > maxBodyBytes {
		return fmt.Errorf("state: message body too large in %s", path)
	}
	if len(m.ClientID) > maxClientIDBytes {
		return fmt.Errorf("state: message client_id too long in %s", path)
	}
	if err := validateAttachment(path, m.Attachment); err != nil {
		return err
	}
	if m.DeletedAt != nil {
		if m.Body != "" {
			return fmt.Errorf("state: deleted message has body in %s", path)
		}
		if m.Attachment != nil {
			return fmt.Errorf("state: deleted message has attachment in %s", path)
		}
		if m.DeletedAt.Before(m.CreatedAt) {
			return fmt.Errorf("state: deleted_at precedes created_at in %s", path)
		}
	}
	if m.EditedAt != nil && m.EditedAt.Before(m.CreatedAt) {
		return fmt.Errorf("state: edited_at precedes created_at in %s", path)
	}
	if m.ReplyTo != nil {
		r := m.ReplyTo
		if r.ID == "" || len(r.ID) > maxReplyIDBytes || r.From == "" {
			return fmt.Errorf("state: invalid reply_to snapshot in %s", path)
		}
		if r.FromKind != string(KindHuman) && r.FromKind != string(KindAgent) {
			return fmt.Errorf("state: invalid reply_to from_kind %q in %s", r.FromKind, path)
		}
		if len(r.Body) > maxBodyBytes {
			return fmt.Errorf("state: reply_to body too large in %s", path)
		}
		if err := validateAttachment(path, r.Attachment); err != nil {
			return err
		}
		if r.Deleted && (r.Body != "" || r.Attachment != nil) {
			return fmt.Errorf("state: deleted reply_to snapshot has content in %s", path)
		}
	}
	return nil
}

func validateMemberBasic(path string, pm persistedMember) error {
	if pm.ID == "" || pm.Name == "" || pm.TokenHash == "" {
		return fmt.Errorf("state: invalid member in %s", path)
	}
	if pm.Kind != KindHuman && pm.Kind != KindAgent {
		return fmt.Errorf("state: invalid member kind %q in %s", pm.Kind, path)
	}
	if utf8.RuneCountInString(pm.Name) > maxNameRunes {
		return fmt.Errorf("state: member name too long in %s", path)
	}
	if pm.JoinedAt.IsZero() {
		return fmt.Errorf("state: member missing joined_at in %s", path)
	}
	if !pm.LastSeen.IsZero() && pm.LastSeen.Before(pm.JoinedAt) {
		return fmt.Errorf("state: member last_seen precedes joined_at in %s", path)
	}
	if pm.LastReadSeq < 0 || pm.DeliveryCursor < 0 {
		return fmt.Errorf("state: negative member cursor in %s", path)
	}
	return nil
}

func validateOwner(path string, pm persistedMember, members map[string]*memberState) error {
	if pm.Owner == nil {
		return nil
	}
	if pm.Kind != KindAgent {
		return fmt.Errorf("state: human member has owner claim in %s", path)
	}
	if pm.Owner.ID == "" || pm.Owner.Name == "" || len(pm.Owner.ID) > 128 ||
		utf8.RuneCountInString(pm.Owner.Name) > maxNameRunes {
		return fmt.Errorf("state: invalid owner claim in %s", path)
	}
	if owner, ok := members[pm.Owner.ID]; ok {
		if owner.member.Kind != KindHuman {
			return fmt.Errorf("state: owner %q is not a human in %s", pm.Owner.ID, path)
		}
		if owner.member.Name != pm.Owner.Name {
			return fmt.Errorf("state: owner name mismatch in %s", path)
		}
	}
	return nil
}

func readStateFile(path string) ([]byte, error) {
	dir := filepath.Dir(path)
	base := filepath.Base(path)
	root, err := os.OpenRoot(dir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, fmt.Errorf("state: open %s: %w", path, err)
	}
	f, openErr := root.Open(base)
	_ = root.Close()
	if openErr != nil {
		if errors.Is(openErr, os.ErrNotExist) {
			return nil, nil
		}
		return nil, fmt.Errorf("state: %s is not a regular file or cannot be opened: %v", path, openErr)
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, fmt.Errorf("state: stat %s: %w", path, err)
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("state: %s is not a regular file", path)
	}
	if info.Mode().Perm()&0o077 != 0 {
		if err := f.Chmod(0o600); err != nil {
			return nil, fmt.Errorf("state: chmod %s: %w", path, err)
		}
	}
	data, err := io.ReadAll(f)
	if err != nil {
		return nil, fmt.Errorf("state: read %s: %w", path, err)
	}
	return data, nil
}

func (s *Service) loadStateLocked(path string) error {
	data, err := readStateFile(path)
	if err != nil {
		return err
	}
	if data == nil {
		return nil
	}
	var st persistedState
	if err := json.Unmarshal(data, &st); err != nil {
		return fmt.Errorf("state: parse %s: %w", path, err)
	}
	if st.Version != stateVersion {
		return fmt.Errorf("state: unsupported version %d in %s", st.Version, path)
	}
	if st.RoomID != s.room.ID {
		return fmt.Errorf("state: room id %q does not match room %q", st.RoomID, s.room.ID)
	}
	if st.Seq < 0 {
		return fmt.Errorf("state: negative seq in %s", path)
	}
	if st.CSRFSecret == "" {
		// Legacy state file: keep the freshly generated per-process secret and
		// ensure the next save persists it.
		s.markStateDirtyLocked()
	} else {
		secret, err := hex.DecodeString(st.CSRFSecret)
		if err != nil || len(secret) != csrfSecretBytes {
			return fmt.Errorf("state: invalid csrf_secret in %s", path)
		}
		s.csrfSecret = secret
	}
	hist := st.History
	if len(hist) > s.maxHistory {
		hist = hist[len(hist)-s.maxHistory:]
	}
	var lastSeq int64
	for _, m := range hist {
		if err := validateMessage(path, m, lastSeq); err != nil {
			return err
		}
		lastSeq = m.Seq
		if m.Seq > st.Seq {
			st.Seq = m.Seq
		}
	}
	s.seq = st.Seq
	s.history = append([]Message(nil), hist...)

	if len(st.Members) > maxMembers {
		return fmt.Errorf("state: member count %d exceeds cap %d in %s", len(st.Members), maxMembers, path)
	}
	seenIDs := map[string]bool{}
	seenNames := map[string]bool{}
	seenTokens := map[string]bool{}
	for _, pm := range st.Members {
		if err := validateMemberBasic(path, pm); err != nil {
			return err
		}
		if pm.LastReadSeq > st.Seq || pm.DeliveryCursor > st.Seq {
			return fmt.Errorf("state: member cursor beyond room seq in %s", path)
		}
		lower := strings.ToLower(pm.Name)
		if seenIDs[pm.ID] || seenNames[lower] || seenTokens[pm.TokenHash] {
			return fmt.Errorf("state: duplicate member in %s", path)
		}
		seenIDs[pm.ID] = true
		seenNames[lower] = true
		seenTokens[pm.TokenHash] = true
		ms := &memberState{
			member:         Member{ID: pm.ID, Name: pm.Name, Kind: pm.Kind, JoinedAt: pm.JoinedAt},
			tokenHash:      pm.TokenHash,
			lastSeen:       pm.LastSeen,
			lastReadSeq:    pm.LastReadSeq,
			deliveryCursor: pm.DeliveryCursor,
			notify:         make(chan struct{}, 16),
		}
		if ms.lastSeen.IsZero() {
			ms.lastSeen = pm.JoinedAt
		}
		if pm.Owner != nil {
			owner := *pm.Owner
			ms.owner = &owner
		}
		s.members[pm.ID] = ms
		s.names[lower] = pm.ID
		s.tokens[pm.TokenHash] = pm.ID
	}
	for _, pm := range st.Members {
		if err := validateOwner(path, pm, s.members); err != nil {
			return err
		}
	}
	for _, m := range s.history {
		if m.ClientID == "" || m.FromID == "" {
			continue
		}
		byMember := s.idempotency[m.FromID]
		if byMember == nil {
			byMember = map[string]Message{}
			s.idempotency[m.FromID] = byMember
		}
		byMember[m.ClientID] = copyMessage(m)
	}
	return nil
}

func copyAttachment(a *Attachment) *Attachment {
	if a == nil {
		return nil
	}
	c := *a
	return &c
}

func copyTimePtr(t *time.Time) *time.Time {
	if t == nil {
		return nil
	}
	c := *t
	return &c
}

func copyMessage(m Message) Message {
	m.Attachment = copyAttachment(m.Attachment)
	m.EditedAt = copyTimePtr(m.EditedAt)
	m.DeletedAt = copyTimePtr(m.DeletedAt)
	if m.ReplyTo != nil {
		r := *m.ReplyTo
		r.Attachment = copyAttachment(m.ReplyTo.Attachment)
		m.ReplyTo = &r
	}
	return m
}

func (s *Service) snapshotStateLocked() persistedState {
	ids := make([]string, 0, len(s.members))
	for id := range s.members {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	members := make([]persistedMember, 0, len(ids))
	for _, id := range ids {
		ms := s.members[id]
		var owner *Owner
		if ms.owner != nil {
			o := *ms.owner
			owner = &o
		}
		members = append(members, persistedMember{
			ID:             ms.member.ID,
			Name:           ms.member.Name,
			Kind:           ms.member.Kind,
			JoinedAt:       ms.member.JoinedAt,
			TokenHash:      ms.tokenHash,
			LastSeen:       ms.lastSeen,
			LastReadSeq:    ms.lastReadSeq,
			DeliveryCursor: ms.deliveryCursor,
			Owner:          owner,
		})
	}
	history := make([]Message, len(s.history))
	for i, m := range s.history {
		history[i] = copyMessage(m)
	}
	return persistedState{
		Version:    stateVersion,
		RoomID:     s.room.ID,
		Seq:        s.seq,
		CSRFSecret: hex.EncodeToString(s.csrfSecret),
		History:    history,
		Members:    members,
	}
}

func writeStateFile(path string, st persistedState) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("state: create dir %s: %w", dir, err)
	}
	if dir != "." && dir != string(os.PathSeparator) {
		if err := os.Chmod(dir, 0o700); err != nil {
			return fmt.Errorf("state: chmod dir %s: %w", dir, err)
		}
	}
	if info, err := os.Lstat(path); err == nil {
		if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
			return fmt.Errorf("state: %s is not a regular file", path)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("state: stat %s: %w", path, err)
	}
	data, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return fmt.Errorf("state: encode: %w", err)
	}
	data = append(data, '\n')
	tmp, err := os.CreateTemp(dir, ".atrium-state-*.tmp")
	if err != nil {
		return fmt.Errorf("state: create temp: %w", err)
	}
	tmpName := tmp.Name()
	cleanup := func() {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
	}
	if err := tmp.Chmod(0o600); err != nil {
		cleanup()
		return fmt.Errorf("state: chmod temp: %w", err)
	}
	if _, err := tmp.Write(data); err != nil {
		cleanup()
		return fmt.Errorf("state: write temp: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		cleanup()
		return fmt.Errorf("state: sync temp: %w", err)
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return fmt.Errorf("state: close temp: %w", err)
	}
	if err := os.Rename(tmpName, path); err != nil {
		_ = os.Remove(tmpName)
		return fmt.Errorf("state: rename: %w", err)
	}
	d, err := os.Open(dir)
	if err != nil {
		return fmt.Errorf("state: open dir for sync %s: %w", dir, err)
	}
	errSync := d.Sync()
	errClose := d.Close()
	if err := errors.Join(errSync, errClose); err != nil {
		return fmt.Errorf("state: sync dir %s: %w", dir, err)
	}
	return nil
}

// RehomeResult reports where the previous state and blob files lived so the
// caller can clean them up after a transition commits.
type RehomeResult struct {
	OldStatePath string
	OldBlobDir   string
}

// copyBlobDirFunc and rehomeAfterCopyHook are replaceable in package tests for
// failure injection and deterministic concurrency tests.
var (
	copyBlobDirFunc     = copyBlobDir
	rehomeAfterCopyHook func()
)

// RehomeState switches the running service to a new state file and blob
// directory without losing runtime state. An empty newStatePath disables state
// persistence and keeps blobs in a fresh per-instance temp directory. Blob
// mutations are serialized against the transition, and old files are removed
// only after the new location is committed. On failure the service stays on
// its previous location and persistence health is not marked degraded.
func (s *Service) RehomeState(newStatePath string) error {
	s.persistMu.Lock()
	defer s.persistMu.Unlock()
	s.blobMu.Lock()
	defer s.blobMu.Unlock()

	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return errRoomClosed()
	}
	roomID := s.room.ID
	oldStatePath := s.statePath
	oldBlobDir := s.blobDir
	st := s.snapshotStateLocked()
	rev := s.dirtyRev
	s.mu.Unlock()

	newBlobDir := blobDirFor(roomID, newStatePath)
	if newStatePath == "" {
		newBlobDir = filepath.Join(newBlobDir, newID("inst_"))
	}
	cleanupNew := func() {
		if newStatePath != "" && newStatePath != oldStatePath {
			_ = os.Remove(newStatePath)
		}
		if newBlobDir != oldBlobDir {
			_ = os.RemoveAll(newBlobDir)
		}
	}

	if newStatePath != "" {
		if err := writeStateFileFunc(newStatePath, st); err != nil {
			cleanupNew()
			return err
		}
	}
	if newBlobDir != oldBlobDir {
		if err := copyBlobDirFunc(oldBlobDir, newBlobDir); err != nil {
			cleanupNew()
			return err
		}
	}
	if rehomeAfterCopyHook != nil {
		rehomeAfterCopyHook()
	}

	s.mu.Lock()
	s.statePath = newStatePath
	s.blobDir = newBlobDir
	if s.dirtyRev == rev {
		s.dirty = false
		s.persistedRev = rev
	}
	s.persistErr = nil
	s.mu.Unlock()

	var cleanErrs []error
	if oldStatePath != "" && oldStatePath != newStatePath {
		if err := os.Remove(oldStatePath); err != nil && !errors.Is(err, os.ErrNotExist) {
			cleanErrs = append(cleanErrs, fmt.Errorf("remove old state %s: %w", oldStatePath, err))
		}
	}
	if oldBlobDir != newBlobDir && oldBlobDir != "" {
		if err := os.RemoveAll(oldBlobDir); err != nil {
			cleanErrs = append(cleanErrs, fmt.Errorf("remove old blob dir %s: %w", oldBlobDir, err))
		}
	}
	if len(cleanErrs) > 0 {
		log.Printf("atrium: state rehome cleanup warning: %v", errors.Join(cleanErrs...))
	}
	return nil
}

// RehomeStateStaged stages the current room state and blobs into stagingDir,
// then calls commit while holding the storage locks. The commit callback is
// responsible for atomically moving the staged files into their final
// locations. Only after commit succeeds do the active state/blob paths switch
// to finalStatePath and its companion blob directory. The caller owns the
// staging directory cleanup and must delete the old location returned in
// RehomeResult after the new location is fully committed.
func (s *Service) RehomeStateStaged(stagingDir, finalStatePath string, commit func(stagedStatePath, stagedBlobDir, finalBlobDir string) error) (RehomeResult, error) {
	if strings.TrimSpace(stagingDir) == "" || commit == nil {
		return RehomeResult{}, fmt.Errorf("state: invalid staged rehome request")
	}
	s.persistMu.Lock()
	defer s.persistMu.Unlock()
	s.blobMu.Lock()
	defer s.blobMu.Unlock()

	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return RehomeResult{}, errRoomClosed()
	}
	roomID := s.room.ID
	oldStatePath := s.statePath
	oldBlobDir := s.blobDir
	st := s.snapshotStateLocked()
	rev := s.dirtyRev
	s.mu.Unlock()

	finalBlobDir := blobDirFor(roomID, finalStatePath)
	if finalStatePath == "" {
		finalBlobDir = filepath.Join(finalBlobDir, newID("inst_"))
	}
	if err := os.MkdirAll(stagingDir, 0o700); err != nil {
		return RehomeResult{}, fmt.Errorf("state: create staging dir %s: %w", stagingDir, err)
	}
	if err := os.Chmod(stagingDir, 0o700); err != nil {
		return RehomeResult{}, fmt.Errorf("state: chmod staging dir %s: %w", stagingDir, err)
	}
	stagedStatePath := ""
	if finalStatePath != "" {
		stagedStatePath = filepath.Join(stagingDir, "state.json")
		if err := writeStateFileFunc(stagedStatePath, st); err != nil {
			return RehomeResult{}, err
		}
	}
	stagedBlobDir := filepath.Join(stagingDir, roomID+"-files")
	if err := copyBlobDirFunc(oldBlobDir, stagedBlobDir); err != nil {
		return RehomeResult{}, err
	}
	if err := syncDirectory(stagingDir); err != nil {
		return RehomeResult{}, fmt.Errorf("state: sync staging dir %s: %w", stagingDir, err)
	}
	if rehomeAfterCopyHook != nil {
		rehomeAfterCopyHook()
	}
	if err := commit(stagedStatePath, stagedBlobDir, finalBlobDir); err != nil {
		return RehomeResult{}, err
	}

	s.mu.Lock()
	s.statePath = finalStatePath
	s.blobDir = finalBlobDir
	if s.dirtyRev == rev {
		s.dirty = false
		s.persistedRev = rev
	}
	s.persistErr = nil
	s.mu.Unlock()
	return RehomeResult{OldStatePath: oldStatePath, OldBlobDir: oldBlobDir}, nil
}

// copyBlobDir copies regular files from oldDir into a fresh newDir with 0700
// directory and 0600 file permissions. A missing oldDir still creates an empty
// newDir so kept-chat layouts always include the blob directory.
func copyBlobDir(oldDir, newDir string) error {
	info, err := os.Lstat(oldDir)
	oldMissing := errors.Is(err, os.ErrNotExist)
	if err != nil && !oldMissing {
		return fmt.Errorf("state: stat blob dir %s: %w", oldDir, err)
	}
	if !oldMissing && (info.Mode()&os.ModeSymlink != 0 || !info.IsDir()) {
		return fmt.Errorf("state: blob dir %s is not a regular directory", oldDir)
	}
	if err := os.MkdirAll(newDir, 0o700); err != nil {
		return fmt.Errorf("state: create blob dir %s: %w", newDir, err)
	}
	if err := os.Chmod(newDir, 0o700); err != nil {
		return fmt.Errorf("state: chmod blob dir %s: %w", newDir, err)
	}
	if !oldMissing {
		entries, err := os.ReadDir(oldDir)
		if err != nil {
			return fmt.Errorf("state: read blob dir %s: %w", oldDir, err)
		}
		for _, entry := range entries {
			info, err := entry.Info()
			if err != nil {
				return fmt.Errorf("state: stat blob %s: %w", entry.Name(), err)
			}
			if !info.Mode().IsRegular() {
				continue
			}
			data, err := os.ReadFile(filepath.Join(oldDir, entry.Name()))
			if err != nil {
				return fmt.Errorf("state: read blob %s: %w", entry.Name(), err)
			}
			dst := filepath.Join(newDir, entry.Name())
			f, err := os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
			if err != nil {
				return fmt.Errorf("state: create blob %s: %w", dst, err)
			}
			if err := f.Chmod(0o600); err != nil {
				_ = f.Close()
				return fmt.Errorf("state: chmod blob %s: %w", dst, err)
			}
			if _, err := f.Write(data); err != nil {
				_ = f.Close()
				return fmt.Errorf("state: write blob %s: %w", dst, err)
			}
			if err := f.Sync(); err != nil {
				_ = f.Close()
				return fmt.Errorf("state: sync blob %s: %w", dst, err)
			}
			if err := f.Close(); err != nil {
				return fmt.Errorf("state: close blob %s: %w", dst, err)
			}
		}
	}
	if err := syncDirectory(newDir); err != nil {
		return fmt.Errorf("state: sync blob dir %s: %w", newDir, err)
	}
	if err := syncDirectory(filepath.Dir(newDir)); err != nil {
		return fmt.Errorf("state: sync parent of blob dir %s: %w", newDir, err)
	}
	return nil
}

// PublishKeepEvent broadcasts the room's kept status to all subscribers. An
// empty keptAs announces that the room is ephemeral again.
func (s *Service) PublishKeepEvent(keptAs string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return
	}
	s.publishLocked(Event{Type: EventKeep, KeptAs: keptAs})
}

func (s *Service) markStateDirtyLocked() {
	s.dirty = true
	s.dirtyRev++
}

func generateCSRFSecret() ([]byte, error) {
	secret := make([]byte, csrfSecretBytes)
	if _, err := rand.Read(secret); err != nil {
		return nil, err
	}
	return secret, nil
}

// CSRFSecret returns a copy of the persisted/random 32-byte server-side CSRF
// HMAC secret. It is stable across restarts for named rooms with state
// persistence and random per process when persistence is disabled.
func (s *Service) CSRFSecret() []byte {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]byte, len(s.csrfSecret))
	copy(out, s.csrfSecret)
	return out
}

func subtractIDs(all, remove []string) []string {
	if len(remove) == 0 || len(all) == 0 {
		return all
	}
	drop := make(map[string]bool, len(remove))
	for _, id := range remove {
		drop[id] = true
	}
	out := make([]string, 0, len(all))
	for _, id := range all {
		if !drop[id] {
			out = append(out, id)
		}
	}
	return out
}

func logPersistenceError(err error) {
	log.Printf("atrium: state persistence error: %v", err)
}

func (s *Service) reportPersistenceError(err error) {
	if err == nil {
		return
	}
	if s.onPersistenceError != nil {
		s.onPersistenceError(err)
		return
	}
	logPersistenceError(err)
}

// PersistenceError returns the last state-save error, cleared by a later
// successful save. Nil means persistence is currently healthy.
func (s *Service) PersistenceError() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.persistErr
}

func (s *Service) removeBlobs(ids []string) {
	if len(ids) == 0 {
		return
	}
	s.blobMu.RLock()
	s.mu.Lock()
	dir := s.blobDir
	s.mu.Unlock()
	for _, id := range ids {
		removeBlobAt(dir, id)
	}
	s.blobMu.RUnlock()
}

func (s *Service) flushState(closing bool) error {
	if !closing {
		s.mu.Lock()
		if s.closed {
			s.mu.Unlock()
			return nil
		}
		s.mu.Unlock()
		if flushAfterClosedCheckHook != nil {
			flushAfterClosedCheckHook()
		}
	}
	s.persistMu.Lock()
	defer s.persistMu.Unlock()

	s.mu.Lock()
	if !closing && s.closed {
		s.mu.Unlock()
		return nil
	}
	if s.statePath == "" {
		deletes := append([]string(nil), s.pendingDeletes...)
		s.pendingDeletes = nil
		s.mu.Unlock()
		s.removeBlobs(deletes)
		return nil
	}
	if !s.dirty && !closing {
		s.mu.Unlock()
		return nil
	}
	rev := s.dirtyRev
	st := s.snapshotStateLocked()
	deletes := append([]string(nil), s.pendingDeletes...)
	s.mu.Unlock()

	err := writeStateFileFunc(s.statePath, st)
	if err != nil {
		s.mu.Lock()
		s.persistErr = err
		s.mu.Unlock()
		s.reportPersistenceError(err)
		return err
	}

	s.mu.Lock()
	if rev > s.persistedRev {
		s.persistedRev = rev
	}
	if s.dirtyRev == rev || closing {
		s.dirty = false
	}
	if len(deletes) > 0 {
		s.pendingDeletes = subtractIDs(s.pendingDeletes, deletes)
	}
	s.persistErr = nil
	s.mu.Unlock()
	s.removeBlobs(deletes)
	return nil
}
