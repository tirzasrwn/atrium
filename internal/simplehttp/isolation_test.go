package simplehttp

import (
	"net/http"
	"testing"
)

func TestNewRoomFixturesHaveIsolatedBlobStorage(t *testing.T) {
	f1 := newRoom(t)
	a1 := newHTTP(t, f1, nil)
	tok, _ := a1.mustJoinAgent("Bot", f1.agentLink)
	up := postMultipart(a1, bearer(tok), map[string]string{"client_id": "iso-1"},
		map[string]uploadFile{"file": {name: "a.txt", data: []byte("keep me")}})
	if up.status != http.StatusOK {
		t.Fatalf("upload status = %d: %s", up.status, up.body)
	}
	att, _ := up.decoded(t)["attachment"].(map[string]any)
	id := field(att, "id")
	if id == "" {
		t.Fatalf("upload missing attachment id: %s", up.body)
	}

	// Creating another fixture must not run orphan cleanup over the first
	// fixture's blob directory.
	f2 := newRoom(t)
	_ = newHTTP(t, f2, nil)

	dl := a1.get("/api/v1/files/"+id, bearer(tok))
	if dl.status != http.StatusOK || string(dl.body) != "keep me" {
		t.Fatalf("download after creating second fixture status=%d body=%q", dl.status, dl.body)
	}
}
