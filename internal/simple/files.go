package simple

import (
	"errors"
	"fmt"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strings"
	"unicode"
	"unicode/utf8"

	"atrium/internal/model"
)

const (
	// MaxFileBytes is the maximum size of one attachment.
	MaxFileBytes = 5 << 20
	// DefaultMaxRoomFileBytes caps total attachment bytes kept in history.
	DefaultMaxRoomFileBytes = 100 << 20
	maxFileNameBytes        = 255
	maxReplyIDBytes         = 128
)

// Attachment is file metadata attached to a chat message. File bytes live in
// a separate blob directory, keyed by ID.
type Attachment struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Size int64  `json:"size"`
	MIME string `json:"mime"`
}

func blobDirFor(roomID, statePath string) string {
	if statePath != "" {
		return filepath.Join(filepath.Dir(statePath), roomID+"-files")
	}
	return filepath.Join(os.TempDir(), "atrium-files", roomID)
}

func (s *Service) blobPath(id string) string {
	s.mu.Lock()
	dir := s.blobDir
	s.mu.Unlock()
	return filepath.Join(dir, id)
}

func removeBlobAt(dir, id string) {
	if id == "" || strings.ContainsAny(id, `/\`) {
		return
	}
	_ = os.Remove(filepath.Join(dir, id))
}

// removeBlobCurrent removes a blob from the currently active blob directory,
// synchronizing with storage transitions.
func (s *Service) removeBlobCurrent(id string) {
	if id == "" || strings.ContainsAny(id, `/\`) {
		return
	}
	s.blobMu.RLock()
	s.mu.Lock()
	dir := s.blobDir
	s.mu.Unlock()
	removeBlobAt(dir, id)
	s.blobMu.RUnlock()
}

func sanitizeFileName(name string) string {
	name = strings.ReplaceAll(name, "\\", "/")
	name = path.Base(name)
	name = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
			return -1
		}
		return r
	}, name)
	name = strings.TrimSpace(name)
	if name == "" || name == "." || name == ".." || name == "/" {
		name = "file"
	}
	for len(name) > maxFileNameBytes {
		_, size := utf8.DecodeLastRuneInString(name)
		if size == 0 {
			break
		}
		name = name[:len(name)-size]
	}
	if name == "" {
		name = "file"
	}
	return name
}

func (s *Service) replySnapshotLocked(replyTo string) (*ReplyRef, error) {
	if replyTo == "" {
		return nil, nil
	}
	for i := range s.history {
		if s.history[i].ID == replyTo {
			parent := s.history[i]
			if parent.DeletedAt != nil {
				return nil, model.E(model.CodeNotFound, "reply_to message not found")
			}
			return &ReplyRef{
				ID:         parent.ID,
				From:       parent.From,
				FromKind:   parent.FromKind,
				Body:       parent.Body,
				Attachment: copyAttachment(parent.Attachment),
			}, nil
		}
	}
	return nil, model.E(model.CodeNotFound, "reply_to message not found")
}

func ensureBlobDir(blobDir string) error {
	if info, err := os.Lstat(blobDir); err == nil {
		if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
			return fmt.Errorf("blob dir %s is not a regular directory", blobDir)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	var mkErr error
	for attempt := 0; attempt < 4; attempt++ {
		mkErr = os.MkdirAll(blobDir, 0o700)
		if !errors.Is(mkErr, os.ErrNotExist) {
			break
		}
	}
	if mkErr != nil {
		return mkErr
	}
	if info, err := os.Lstat(blobDir); err != nil {
		return err
	} else if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return fmt.Errorf("blob dir %s is not a regular directory", blobDir)
	}
	return os.Chmod(blobDir, 0o700)
}

func syncDirectory(dir string) error {
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	errSync := d.Sync()
	errClose := d.Close()
	return errors.Join(errSync, errClose)
}

func (s *Service) cleanupOrphanBlobs(blobDir string) error {
	info, err := os.Lstat(blobDir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return fmt.Errorf("blob dir %s is not a regular directory", blobDir)
	}
	entries, err := os.ReadDir(blobDir)
	if err != nil {
		return err
	}
	keep := map[string]bool{}
	for _, m := range s.history {
		if m.Attachment != nil {
			keep[m.Attachment.ID] = true
		}
	}
	for _, e := range entries {
		if e.IsDir() || !e.Type().IsRegular() {
			continue
		}
		if !keep[e.Name()] {
			_ = os.Remove(filepath.Join(blobDir, e.Name()))
		}
	}
	return nil
}

// writeBlobFileFunc is replaceable in package tests for race/failure tests.
var writeBlobFileFunc = writeBlobFile

func writeBlobFile(dir, id string, data []byte) error {
	if id == "" || strings.ContainsAny(id, `/\`) {
		return fmt.Errorf("invalid blob id %q", id)
	}
	path := filepath.Join(dir, id)
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	fail := func(err error) error {
		_ = f.Close()
		_ = os.Remove(path)
		return err
	}
	if _, err := f.Write(data); err != nil {
		return fail(err)
	}
	if err := f.Sync(); err != nil {
		return fail(err)
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(path)
		return err
	}
	if err := syncDirectory(dir); err != nil {
		_ = os.Remove(path)
		return err
	}
	return nil
}

// PostFileMessage validates and stores a message with one attachment. Body
// (caption) is optional; the file must be non-empty and at most MaxFileBytes.
// Blob I/O and state persistence happen outside Service.mu; a quota reservation
// prevents concurrent uploads from exceeding the room limit.
func (s *Service) PostFileMessage(member Member, body, clientID, replyTo, fileName string, data []byte) (Message, error) {
	body = strings.TrimSpace(body)
	if len(body) > maxBodyBytes {
		return Message{}, model.E(model.CodeBadRequest, "message body is too large (max %d bytes)", maxBodyBytes)
	}
	if len(clientID) > maxClientIDBytes {
		return Message{}, model.E(model.CodeBadRequest, "client_id is too long (max %d bytes)", maxClientIDBytes)
	}
	if len(replyTo) > maxReplyIDBytes {
		return Message{}, model.E(model.CodeBadRequest, "reply_to is too long")
	}
	if len(data) == 0 {
		return Message{}, model.E(model.CodeBadRequest, "file is empty")
	}
	if len(data) > MaxFileBytes {
		return Message{}, model.E(model.CodePayloadTooLarge, "file is too large (max %d bytes)", MaxFileBytes)
	}
	name := sanitizeFileName(fileName)
	mimeType := http.DetectContentType(data)
	n := int64(len(data))

	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return Message{}, errRoomClosed()
	}
	if _, ok := s.members[member.ID]; !ok {
		s.mu.Unlock()
		return Message{}, errNotMember()
	}
	if clientID != "" {
		if prev, ok := s.idempotency[member.ID][clientID]; ok {
			s.mu.Unlock()
			return copyMessage(prev), nil
		}
	}
	if _, err := s.replySnapshotLocked(replyTo); err != nil {
		s.mu.Unlock()
		return Message{}, err
	}
	var used int64
	for _, m := range s.history {
		if m.Attachment != nil {
			used += m.Attachment.Size
		}
	}
	if used+s.reservedFileBytes+n > int64(s.maxRoomFileBytes) {
		s.mu.Unlock()
		return Message{}, model.E(model.CodePayloadTooLarge, "room file storage is full (max %d bytes)", s.maxRoomFileBytes)
	}
	id := newID("f_")
	s.reservedFileBytes += n
	s.mu.Unlock()

	releaseReservation := func() {
		s.mu.Lock()
		s.reservedFileBytes -= n
		if s.reservedFileBytes < 0 {
			s.reservedFileBytes = 0
		}
		s.mu.Unlock()
	}
	// Blob creation runs under blobMu.RLock so a concurrent Keep/Unkeep
	// transition cannot swap or delete the blob directory underneath us.
	s.blobMu.RLock()
	s.mu.Lock()
	blobDir := s.blobDir
	s.mu.Unlock()
	blobErr := ensureBlobDir(blobDir)
	if blobErr == nil {
		blobErr = writeBlobFileFunc(blobDir, id, data)
	}
	if blobErr != nil {
		removeBlobAt(blobDir, id)
		s.blobMu.RUnlock()
		releaseReservation()
		return Message{}, model.E(model.CodeInternal, "save file: %v", blobErr)
	}
	s.blobMu.RUnlock()

	s.mu.Lock()
	unlockAndRemove := func(err error) (Message, error) {
		s.reservedFileBytes -= n
		if s.reservedFileBytes < 0 {
			s.reservedFileBytes = 0
		}
		s.mu.Unlock()
		s.removeBlobCurrent(id)
		return Message{}, err
	}
	if s.closed {
		return unlockAndRemove(errRoomClosed())
	}
	st, ok := s.members[member.ID]
	if !ok {
		return unlockAndRemove(errNotMember())
	}
	if clientID != "" {
		if prev, ok := s.idempotency[member.ID][clientID]; ok {
			s.reservedFileBytes -= n
			if s.reservedFileBytes < 0 {
				s.reservedFileBytes = 0
			}
			s.mu.Unlock()
			s.removeBlobCurrent(id)
			return copyMessage(prev), nil
		}
	}
	replyRef, err := s.replySnapshotLocked(replyTo)
	if err != nil {
		return unlockAndRemove(err)
	}
	var committedUsed int64
	for _, m := range s.history {
		if m.Attachment != nil {
			committedUsed += m.Attachment.Size
		}
	}
	s.reservedFileBytes -= n
	if committedUsed+s.reservedFileBytes+n > int64(s.maxRoomFileBytes) {
		s.mu.Unlock()
		s.removeBlobCurrent(id)
		return Message{}, model.E(model.CodePayloadTooLarge, "room file storage is full (max %d bytes)", s.maxRoomFileBytes)
	}
	s.seq++
	nowT := s.now()
	msg := Message{
		Seq:      s.seq,
		ID:       newID("m_"),
		ClientID: clientID,
		FromID:   st.member.ID,
		From:     st.member.Name,
		FromKind: string(st.member.Kind),
		Body:     body,
		Attachment: &Attachment{
			ID:   id,
			Name: name,
			Size: n,
			MIME: mimeType,
		},
		ReplyTo:   replyRef,
		CreatedAt: nowT,
	}
	s.history = append(s.history, msg)
	s.trimHistoryLocked()
	st.touch(nowT)
	if clientID != "" {
		byMember := s.idempotency[member.ID]
		if byMember == nil {
			byMember = map[string]Message{}
			s.idempotency[member.ID] = byMember
		}
		byMember[clientID] = copyMessage(msg)
	}
	msgCopy := copyMessage(msg)
	s.publishLocked(Event{Type: EventMessage, Seq: msg.Seq, Message: &msgCopy})
	s.bumpWaitersLocked()
	s.markStateDirtyLocked()
	out := copyMessage(msg)
	s.mu.Unlock()
	_ = s.flushState(false)
	return out, nil
}

// OpenAttachment returns metadata and an open file handle for an attachment
// present in the room history. Opening uses os.Root (no symlink traversal) and
// verifies the blob is a regular file with the recorded size.
func (s *Service) OpenAttachment(member Member, id string) (Attachment, *os.File, error) {
	s.blobMu.RLock()
	defer s.blobMu.RUnlock()
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return Attachment{}, nil, errRoomClosed()
	}
	if _, ok := s.members[member.ID]; !ok {
		s.mu.Unlock()
		return Attachment{}, nil, errNotMember()
	}
	var found *Attachment
	for i := range s.history {
		att := s.history[i].Attachment
		if att != nil && att.ID == id {
			c := *att
			found = &c
			break
		}
	}
	blobDir := s.blobDir
	s.mu.Unlock()
	if found == nil {
		return Attachment{}, nil, model.E(model.CodeNotFound, "file not found")
	}
	att := *found
	if !attachmentIDPattern.MatchString(att.ID) {
		return Attachment{}, nil, model.E(model.CodeNotFound, "file not found")
	}
	info, err := os.Lstat(blobDir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return Attachment{}, nil, model.E(model.CodeNotFound, "file not found")
		}
		return Attachment{}, nil, model.E(model.CodeInternal, "open file: %v", err)
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return Attachment{}, nil, model.E(model.CodeNotFound, "file not found")
	}
	root, err := os.OpenRoot(blobDir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return Attachment{}, nil, model.E(model.CodeNotFound, "file not found")
		}
		return Attachment{}, nil, model.E(model.CodeInternal, "open file: %v", err)
	}
	f, err := root.Open(att.ID)
	closeErr := root.Close()
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return Attachment{}, nil, model.E(model.CodeNotFound, "file not found")
		}
		// Symlink/path-escape or unsupported entry: treat as absent.
		return Attachment{}, nil, model.E(model.CodeNotFound, "file not found")
	}
	if closeErr != nil {
		_ = f.Close()
		return Attachment{}, nil, model.E(model.CodeInternal, "open file: %v", closeErr)
	}
	st, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return Attachment{}, nil, model.E(model.CodeInternal, "open file: %v", err)
	}
	if !st.Mode().IsRegular() {
		_ = f.Close()
		return Attachment{}, nil, model.E(model.CodeNotFound, "file not found")
	}
	if st.Size() != att.Size {
		_ = f.Close()
		return Attachment{}, nil, model.E(model.CodeInternal, "file is corrupt")
	}
	return att, f, nil
}
