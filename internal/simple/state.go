package simple

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

const stateVersion = 1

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
		if m.Seq <= 0 || m.ID == "" || m.FromID == "" {
			return fmt.Errorf("state: invalid history message in %s", path)
		}
		if m.Seq > st.Seq {
			st.Seq = m.Seq
		}
		if m.Seq > lastSeq {
			lastSeq = m.Seq
		}
	}
	s.seq = st.Seq
	s.history = append([]Message(nil), hist...)
	seenIDs := map[string]bool{}
	seenNames := map[string]bool{}
	seenTokens := map[string]bool{}
	for _, pm := range st.Members {
		if pm.ID == "" || pm.Name == "" || (pm.Kind != KindHuman && pm.Kind != KindAgent) || pm.TokenHash == "" {
			return fmt.Errorf("state: invalid member in %s", path)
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
		if ms.deliveryCursor > s.seq {
			ms.deliveryCursor = s.seq
		}
		if pm.Owner != nil {
			owner := *pm.Owner
			ms.owner = &owner
		}
		s.members[pm.ID] = ms
		s.names[lower] = pm.ID
		s.tokens[pm.TokenHash] = pm.ID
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

func (s *Service) saveStateLocked() error {
	if s.statePath == "" {
		return nil
	}
	dir := filepath.Dir(s.statePath)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("state: create dir %s: %w", dir, err)
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		return fmt.Errorf("state: chmod dir %s: %w", dir, err)
	}
	if info, err := os.Lstat(s.statePath); err == nil {
		if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
			return fmt.Errorf("state: %s is not a regular file", s.statePath)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("state: stat %s: %w", s.statePath, err)
	}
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
	st := persistedState{
		Version: stateVersion,
		RoomID:  s.room.ID,
		Seq:     s.seq,
		History: append([]Message(nil), s.history...),
		Members: members,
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
	if err := os.Rename(tmpName, s.statePath); err != nil {
		_ = os.Remove(tmpName)
		return fmt.Errorf("state: rename: %w", err)
	}
	if d, err := os.Open(dir); err == nil {
		_ = d.Sync()
		_ = d.Close()
	}
	return nil
}
