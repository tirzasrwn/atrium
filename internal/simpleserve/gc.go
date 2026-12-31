package simpleserve

import (
	"errors"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"atrium/internal/roomstate"
	"atrium/internal/simple"
)

const (
	// randomRoomRetention keeps auto-generated default-start rooms long enough
	// to resume them after a break; named rooms are never auto-deleted.
	randomRoomRetention    = 14 * 24 * time.Hour
	orphanBlobDirRetention = 24 * time.Hour
)

var randomRoomNamePattern = regexp.MustCompile(`^atrium-room-[0-9a-f]{4}$`)

// gcStartHook is replaceable in tests to observe GC startup ordering.
var gcStartHook func(currentRoomID string)

func latestModTime(path string, fallback time.Time) time.Time {
	info, err := os.Lstat(path)
	if err != nil {
		return fallback
	}
	if info.ModTime().After(fallback) {
		return info.ModTime()
	}
	return fallback
}

func removePath(path string) {
	if err := os.RemoveAll(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		log.Printf("atrium: cleanup %s: %v", path, err)
	}
}

// lockRoomForGC acquires both the config-room lock used by simpleserve and the
// legacy/fallback state lock, leaving both lockfiles in place after release.
func lockRoomForGC(configDir, stateDir, roomID string) (func(), bool) {
	releaseConfig, ok, err := simple.TryLockFile(roomLockPath(configDir, roomID))
	if err != nil || !ok {
		return nil, false
	}
	stateLockPath := filepath.Join(stateDir, roomID+".json.lock")
	releaseState, ok, err := simple.TryLockFile(stateLockPath)
	if err != nil || !ok {
		releaseConfig()
		return nil, false
	}
	return func() {
		releaseState()
		releaseConfig()
	}, true
}

// gcRoomArtifacts best-effort removes abandoned auto-generated random-room
// state/blob files and orphaned blob directories. It never touches the current
// room, named rooms, recent rooms, or rooms whose state lock is held by an
// active process.
func gcRoomArtifacts(configDir, stateDir, currentRoomID string, now time.Time) {
	if strings.TrimSpace(stateDir) == "" {
		return
	}
	if gcStartHook != nil {
		gcStartHook(currentRoomID)
	}
	roomsDir := filepath.Join(configDir, "rooms")
	entries, err := os.ReadDir(roomsDir)
	if err == nil {
		for _, entry := range entries {
			if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".json") {
				continue
			}
			roomPath := filepath.Join(roomsDir, entry.Name())
			file, ok, err := roomstate.Load(roomPath)
			if err != nil || !ok {
				continue
			}
			if file.RoomID == currentRoomID || !randomRoomNamePattern.MatchString(file.RoomName) {
				continue
			}
			statePath := filepath.Join(stateDir, file.RoomID+".json")
			blobDir := filepath.Join(stateDir, file.RoomID+"-files")
			_, stateErr := os.Lstat(statePath)
			_, blobErr := os.Lstat(blobDir)
			if errors.Is(stateErr, os.ErrNotExist) && errors.Is(blobErr, os.ErrNotExist) {
				continue
			}
			lastUsed := file.CreatedAt
			lastUsed = latestModTime(statePath, lastUsed)
			lastUsed = latestModTime(blobDir, lastUsed)
			if now.Sub(lastUsed) <= randomRoomRetention {
				continue
			}
			release, acquired := lockRoomForGC(configDir, stateDir, file.RoomID)
			if !acquired {
				continue
			}
			removePath(statePath)
			removePath(blobDir)
			release()
		}
	}

	stateEntries, err := os.ReadDir(stateDir)
	if err != nil {
		return
	}
	for _, entry := range stateEntries {
		name := entry.Name()
		if strings.HasSuffix(name, ".tmp") && strings.HasPrefix(name, ".atrium-state-") {
			info, err := entry.Info()
			if err == nil && now.Sub(info.ModTime()) > orphanBlobDirRetention {
				removePath(filepath.Join(stateDir, name))
			}
			continue
		}
		if !entry.IsDir() || !strings.HasSuffix(name, "-files") {
			continue
		}
		roomID := strings.TrimSuffix(name, "-files")
		if roomID == currentRoomID {
			continue
		}
		if _, err := os.Lstat(filepath.Join(stateDir, roomID+".json")); err == nil {
			continue
		}
		info, err := entry.Info()
		if err != nil || now.Sub(info.ModTime()) <= orphanBlobDirRetention {
			continue
		}
		release, acquired := lockRoomForGC(configDir, stateDir, roomID)
		if !acquired {
			continue
		}
		removePath(filepath.Join(stateDir, name))
		release()
	}
}
