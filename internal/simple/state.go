package simple

import (
	"encoding/json"
	"errors"
	"fmt"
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

const stateVersion = 1

var attachmentIDPattern = regexp.MustCompile(`^f_[A-Za-z0-9_-]{1,64}$`)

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
	Version int               `json:"version"`
	RoomID  string            `json:"room_id"`
	Seq     int64             `json:"seq"`
	History []Message         `json:"history"`
	Members []persistedMember `json:"members"`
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

func (s *Service) loadStateLocked(path string) error {
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("state: stat %s: %w", path, err)
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		return fmt.Errorf("state: %s is not a regular file", path)
	}
	if info.Mode().Perm()&0o077 != 0 {
		if err := os.Chmod(path, 0o600); err != nil {
			return fmt.Errorf("state: chmod %s: %w", path, err)
		}
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("state: read %s: %w", path, err)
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
		byMember[m.ClientID] = m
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

func copyMessage(m Message) Message {
	m.Attachment = copyAttachment(m.Attachment)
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
		Version: stateVersion,
		RoomID:  s.room.ID,
		Seq:     s.seq,
		History: history,
		Members: members,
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

func (s *Service) markStateDirtyLocked() {
	s.dirty = true
	s.dirtyRev++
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
	for _, id := range ids {
		if id == "" {
			continue
		}
		_ = os.Remove(s.blobPath(id))
	}
}

func (s *Service) flushState(closing bool) error {
	if !closing {
		s.mu.Lock()
		if s.closed {
			s.mu.Unlock()
			return nil
		}
		s.mu.Unlock()
	}
	s.persistMu.Lock()
	defer s.persistMu.Unlock()

	if s.statePath == "" {
		s.mu.Lock()
		deletes := append([]string(nil), s.pendingDeletes...)
		s.pendingDeletes = nil
		s.mu.Unlock()
		s.removeBlobs(deletes)
		return nil
	}

	s.mu.Lock()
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
