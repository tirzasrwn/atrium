package simple

import (
	"errors"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strings"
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
	return filepath.Join(s.blobDir, id)
}

func (s *Service) removeBlob(id string) {
	if id == "" {
		return
	}
	_ = os.Remove(s.blobPath(id))
}

func sanitizeFileName(name string) string {
	name = strings.ReplaceAll(name, "\\", "/")
	name = path.Base(name)
	name = strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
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
			return &ReplyRef{
				ID:         parent.ID,
				From:       parent.From,
				FromKind:   parent.FromKind,
				Body:       parent.Body,
				Attachment: parent.Attachment,
			}, nil
		}
	}
	return nil, model.E(model.CodeNotFound, "reply_to message not found")
}

func (s *Service) ensureBlobDirLocked() error {
	if err := os.MkdirAll(s.blobDir, 0o700); err != nil {
		return err
	}
	return os.Chmod(s.blobDir, 0o700)
}

func (s *Service) cleanupOrphanBlobsLocked() {
	entries, err := os.ReadDir(s.blobDir)
	if err != nil {
		return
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
			_ = os.Remove(filepath.Join(s.blobDir, e.Name()))
		}
	}
}

// PostFileMessage validates and stores a message with one attachment. Body
// (caption) is optional; the file must be non-empty and at most MaxFileBytes.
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

	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return Message{}, errRoomClosed()
	}
	st, ok := s.members[member.ID]
	if !ok {
		return Message{}, errNotMember()
	}
	if clientID != "" {
		if prev, ok := s.idempotency[member.ID][clientID]; ok {
			return prev, nil
		}
	}
	replyRef, err := s.replySnapshotLocked(replyTo)
	if err != nil {
		return Message{}, err
	}
	var used int64
	for _, m := range s.history {
		if m.Attachment != nil {
			used += m.Attachment.Size
		}
	}
	if used+int64(len(data)) > int64(s.maxRoomFileBytes) {
		return Message{}, model.E(model.CodePayloadTooLarge, "room file storage is full (max %d bytes)", s.maxRoomFileBytes)
	}
	if err := s.ensureBlobDirLocked(); err != nil {
		return Message{}, model.E(model.CodeInternal, "save file: %v", err)
	}
	id := newID("f_")
	blob := s.blobPath(id)
	f, err := os.OpenFile(blob, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return Message{}, model.E(model.CodeInternal, "save file: %v", err)
	}
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		_ = os.Remove(blob)
		return Message{}, model.E(model.CodeInternal, "save file: %v", err)
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(blob)
		return Message{}, model.E(model.CodeInternal, "save file: %v", err)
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
			Size: int64(len(data)),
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
		byMember[clientID] = msg
	}
	msgCopy := msg
	s.publishLocked(Event{Type: EventMessage, Seq: msg.Seq, Message: &msgCopy})
	s.bumpWaitersLocked()
	_ = s.saveStateLocked()
	return msg, nil
}

// OpenAttachment returns metadata and an open file handle for an attachment
// present in the room history.
func (s *Service) OpenAttachment(member Member, id string) (Attachment, *os.File, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return Attachment{}, nil, errRoomClosed()
	}
	if _, ok := s.members[member.ID]; !ok {
		return Attachment{}, nil, errNotMember()
	}
	for i := range s.history {
		att := s.history[i].Attachment
		if att != nil && att.ID == id {
			f, err := os.Open(s.blobPath(att.ID))
			if err != nil {
				if errors.Is(err, os.ErrNotExist) {
					return Attachment{}, nil, model.E(model.CodeNotFound, "file not found")
				}
				return Attachment{}, nil, model.E(model.CodeInternal, "open file: %v", err)
			}
			return *att, f, nil
		}
	}
	return Attachment{}, nil, model.E(model.CodeNotFound, "file not found")
}
