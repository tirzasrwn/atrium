package simple

import (
	"context"
	"errors"
	"testing"
	"time"

	"atrium/internal/model"
)

func TestHardMemberCapEvictsOldestOfflineAndCleansUp(t *testing.T) {
	s, clock := testService(t, nil)
	const offlineCount = 256
	const activeCount = 256 // total cap 512 with maxOfflineMembers=256
	const capTotal = offlineCount + activeCount

	firstToken := ""
	firstID := ""
	activeID := ""
	for i := 0; i < offlineCount; i++ {
		tok, m, err := s.JoinAgent(agentLinkToken, "off-"+itoa3(i))
		if err != nil {
			t.Fatalf("join off-%03d: %v", i, err)
		}
		if i == 0 {
			firstToken = tok
			firstID = m.ID
		}
		clock.Advance(time.Second)
	}
	clock.Advance(61 * time.Second)

	for i := 0; i < activeCount; i++ {
		_, m, err := s.JoinAgent(agentLinkToken, "act-"+itoa3(i))
		if err != nil {
			t.Fatalf("join act-%03d: %v", i, err)
		}
		if i == 0 {
			activeID = m.ID
		}
	}

	s.mu.Lock()
	before := len(s.members)
	s.mu.Unlock()
	if before != capTotal {
		t.Fatalf("member table before overflow = %d, want %d", before, capTotal)
	}

	_, overflow, err := s.JoinAgent(agentLinkToken, "overflow")
	if err != nil {
		t.Fatalf("overflow join with offline candidate: %v", err)
	}
	if overflow.Name != "overflow" {
		t.Fatalf("overflow member = %+v", overflow)
	}
	s.mu.Lock()
	n := len(s.members)
	_, firstStill := s.members[firstID]
	_, activeStill := s.members[activeID]
	_, nameStill := s.names["off-000"]
	s.mu.Unlock()
	if n != capTotal {
		t.Fatalf("member table after cap eviction = %d, want %d", n, capTotal)
	}
	if firstStill {
		t.Fatal("oldest offline member should have been evicted at the hard cap")
	}
	if !activeStill {
		t.Fatal("active member should be retained while an offline member is evicted")
	}
	if nameStill {
		t.Fatal("evicted member name should have been freed")
	}
	if _, err := s.AuthorizeAgent(firstToken); errCode(t, err) != model.CodeInvalidToken {
		t.Fatalf("evicted member token should be revoked, got %v", err)
	}

	_, reuse, err := s.JoinAgent(agentLinkToken, "off-000")
	if err != nil {
		t.Fatalf("join using freed name: %v", err)
	}
	if reuse.Name != "off-000" {
		t.Fatalf("reused member = %+v", reuse)
	}
	s.mu.Lock()
	n = len(s.members)
	s.mu.Unlock()
	if n != capTotal {
		t.Fatalf("member table after second cap overflow = %d, want %d", n, capTotal)
	}
}

func TestHardMemberCapRejectsWhenAllActive(t *testing.T) {
	s, _ := testService(t, nil)
	const capTotal = 512
	for i := 0; i < capTotal; i++ {
		if _, _, err := s.JoinAgent(agentLinkToken, "active-"+itoa3(i)); err != nil {
			t.Fatalf("join active-%03d: %v", i, err)
		}
	}
	_, _, err := s.JoinAgent(agentLinkToken, "overflow")
	var me *model.Error
	if !errors.As(err, &me) {
		t.Fatalf("overflow join error = %T %v, want *model.Error", err, err)
	}
	if me.Code != model.CodeRateLimited || me.RetryAfter != 60 {
		t.Fatalf("overflow join error = %+v, want rate_limited retry 60", me)
	}
	if me.Message == "" {
		t.Fatal("rate_limited error should have a clear message")
	}
	s.mu.Lock()
	n := len(s.members)
	_, added := s.names["overflow"]
	s.mu.Unlock()
	if n != capTotal {
		t.Fatalf("member table after rejected join = %d, want %d", n, capTotal)
	}
	if added {
		t.Fatal("rejected join must not register a member")
	}
}

func TestHardMemberCapRejectsWhenAllSubscribed(t *testing.T) {
	s, clock := testService(t, nil)
	const capTotal = 512
	members := make([]Member, 0, capTotal)
	for i := 0; i < capTotal; i++ {
		_, m, err := s.JoinAgent(agentLinkToken, "sub-"+itoa3(i))
		if err != nil {
			t.Fatalf("join sub-%03d: %v", i, err)
		}
		members = append(members, m)
	}
	for i := range members {
		if _, err := s.Subscribe(context.Background(), members[i]); err != nil {
			t.Fatalf("subscribe sub-%03d: %v", i, err)
		}
	}
	clock.Advance(25 * time.Hour)

	_, _, err := s.JoinAgent(agentLinkToken, "overflow")
	if errCode(t, err) != model.CodeRateLimited {
		t.Fatalf("overflow join with all subscribed = %v, want rate_limited", err)
	}
	s.mu.Lock()
	n := len(s.members)
	s.mu.Unlock()
	if n != capTotal {
		t.Fatalf("member table after subscribed overflow = %d, want %d", n, capTotal)
	}
}
