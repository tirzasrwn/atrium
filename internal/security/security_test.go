package security

import (
	"encoding/base64"
	"errors"
	"strings"
	"testing"
	"time"

	"atrium/internal/model"
)

func TestRandomToken(t *testing.T) {
	a, err := RandomToken(32)
	if err != nil {
		t.Fatalf("RandomToken(32): %v", err)
	}
	if len(a) != 43 {
		t.Fatalf("len(RandomToken(32)) = %d, want 43", len(a))
	}
	if strings.ContainsAny(a, "+/=") {
		t.Fatalf("token is not base64url raw: %q", a)
	}
	raw, err := base64.RawURLEncoding.DecodeString(a)
	if err != nil {
		t.Fatalf("decode token: %v", err)
	}
	if len(raw) != 32 {
		t.Fatalf("decoded len = %d, want 32", len(raw))
	}
	b, err := RandomToken(32)
	if err != nil {
		t.Fatalf("RandomToken(32): %v", err)
	}
	if a == b {
		t.Fatal("two random tokens are equal")
	}
	for _, n := range []int{0, -1} {
		if _, err := RandomToken(n); err == nil {
			t.Fatalf("RandomToken(%d) expected error", n)
		}
	}
}

func TestHashToken(t *testing.T) {
	got := HashToken("abc")
	want := "ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad"
	if got != want {
		t.Fatalf("HashToken(abc) = %q, want %q", got, want)
	}
	if HashToken("abc") != HashToken("abc") {
		t.Fatal("hash is not deterministic")
	}
	if HashToken("abc") == HashToken("abd") {
		t.Fatal("different inputs produced same hash")
	}
}

func TestDetectSecret(t *testing.T) {
	tests := []struct {
		name  string
		input string
		want  bool
		pat   string
	}{
		{"private key rsa", "-----BEGIN RSA PRIVATE KEY-----\nMIIEow...", true, "private_key"},
		{"private key generic", "-----BEGIN PRIVATE KEY-----", true, "private_key"},
		{"private key openssh", "-----BEGIN OPENSSH PRIVATE KEY-----", true, "private_key"},
		{"aws key", "AKIAIOSFODNN7EXAMPLE", true, "aws_access_key"},
		{"github ghp", "ghp_0123456789abcdefghijklmnopqrstuvwxyz", true, "github_token"},
		{"github pat", "github_pat_11ABCDEFG0123456789_abcdefghijklmnopqrstuvwxyz", true, "github_token"},
		{"openai key", "sk-1234567890abcdef1234567890abcdef", true, "openai_key"},
		{"openai project key", "sk-proj-1234567890abcdef1234567890abcdef", true, "openai_key"},
		{"bearer token", "Authorization: Bearer abcdefghijklmnopqrstuvwxyz0123456789", true, "bearer_token"},
		{"password assignment", "password=supersecret123", true, "secret_assignment"},
		{"uppercase password quoted", `PASSWORD: "hunter2hunter2"`, true, "secret_assignment"},
		{"api key assignment", "api_key = abcdefgh1234", true, "secret_assignment"},
		{"apikey assignment", "apikey: '12345678'", true, "secret_assignment"},
		{"access key assignment", "access_key = ABCDEFGH12345678", true, "secret_assignment"},
		{"token assignment", "token: tok_abcdefgh123", true, "secret_assignment"},
		{"secret assignment", "secret = topsecretvalue", true, "secret_assignment"},
		{"prefixed env password", "DB_PASSWORD=supersecret123", true, "secret_assignment"},
		{"header api key", "X-Api-Key: abcdefgh1234", true, "secret_assignment"},
		{"pwd assignment", "pwd=12345678", true, "secret_assignment"},
		{"passwd assignment", "passwd: 12345678", true, "secret_assignment"},
		{"postgres url", "postgres://user:pass@localhost:5432/db", true, "credential_url"},
		{"postgresql url", "postgresql://user:pass@localhost:5432/db", true, "credential_url"},
		{"mysql url", "mysql://root:secret@127.0.0.1:3306/db", true, "credential_url"},
		{"mongodb url", "mongodb://user:pass@host:27017/db", true, "credential_url"},
		{"mongodb srv url", "mongodb+srv://user:pass@cluster.example/db", true, "credential_url"},
		{"redis url", "redis://user:pass@host:6379/0", true, "credential_url"},
		{"amqp url", "amqp://guest:guest@host:5672/", true, "credential_url"},
		{"mixed case credential url", "Postgres://User:Pass@Host/db", true, "credential_url"},
		{"prose about password", "The password is stored hashed; tokens expire after 24 hours.", false, ""},
		{"postgres without creds", "postgres://localhost:5432/mydb", false, ""},
		{"mysql without creds", "mysql://localhost/mydb", false, ""},
		{"short password", "password=short", false, ""},
		{"prose", "hello world, this is a normal chat message", false, ""},
		{"certificate", "-----BEGIN CERTIFICATE-----", false, ""},
		{"mentions sk word", "task-management is useful", false, ""},
		{"empty", "", false, ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			pat, found := DetectSecret(tc.input)
			if found != tc.want {
				t.Fatalf("DetectSecret(%q) found=%v want=%v (pattern=%q)", tc.input, found, tc.want, pat)
			}
			if found {
				if pat == "" {
					t.Fatal("found secret but pattern name empty")
				}
				if pat == tc.input {
					t.Fatal("pattern name must not be the secret value")
				}
				if tc.pat != "" && pat != tc.pat {
					t.Fatalf("pattern = %q, want %q", pat, tc.pat)
				}
				if tc.input != "" && strings.Contains(pat, tc.input) {
					t.Fatal("pattern leaked secret value")
				}
			} else if pat != "" {
				t.Fatalf("not found but pattern = %q", pat)
			}
		})
	}
}

func TestCheckMessage(t *testing.T) {
	secret := "super-secret-value-123"
	if err := CheckMessage("normal message **ok**", []model.Attachment{{Name: "log.txt", Content: "all good"}}); err != nil {
		t.Fatalf("CheckMessage clean = %v, want nil", err)
	}

	cases := []struct {
		name        string
		body        string
		attachments []model.Attachment
		wantField   string
		wantPat     string
	}{
		{"body aws", "here AKIAIOSFODNN7EXAMPLE", nil, "body", "aws_access_key"},
		{"body password", "password=" + secret, nil, "body", "secret_assignment"},
		{"attachment name", "ok", []model.Attachment{{Name: "password=" + secret, Content: "x"}}, "attachments[0].name", "secret_assignment"},
		{"attachment content", "ok", []model.Attachment{{Name: "log.txt", Content: "ghp_0123456789abcdefghijklmnopqrstuvwxyz"}}, "attachments[0].content", "github_token"},
		{"second attachment", "ok", []model.Attachment{{Name: "a.txt", Content: "x"}, {Name: "b.txt", Content: "postgres://u:pass@host/db"}}, "attachments[1].content", "credential_url"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := CheckMessage(tc.body, tc.attachments)
			if err == nil {
				t.Fatal("expected error")
			}
			var me *model.Error
			if !errors.As(err, &me) {
				t.Fatalf("error type = %T, want *model.Error", err)
			}
			if me.Code != model.CodeSecretDetected {
				t.Fatalf("code = %q, want %q", me.Code, model.CodeSecretDetected)
			}
			if !strings.Contains(me.Message, tc.wantField) {
				t.Fatalf("message %q does not name field %q", me.Message, tc.wantField)
			}
			if !strings.Contains(me.Message, tc.wantPat) {
				t.Fatalf("message %q does not name pattern %q", me.Message, tc.wantPat)
			}
			if strings.Contains(me.Message, secret) || strings.Contains(me.Message, "AKIAIOSFODNN7EXAMPLE") || strings.Contains(me.Message, "ghp_0123456789") || strings.Contains(me.Message, "pass@host") {
				t.Fatalf("message leaked secret value: %q", me.Message)
			}
		})
	}
}

func TestBucketAllowAndRefill(t *testing.T) {
	base := time.Date(2026, 12, 16, 10, 0, 0, 0, time.UTC)
	b := NewBucket(60, 3) // 1 token/sec, burst 3

	for i := 0; i < 3; i++ {
		ok, retry := b.Allow(base.Add(time.Duration(i) * time.Millisecond))
		if !ok || retry != 0 {
			t.Fatalf("initial allow %d: ok=%v retry=%v", i, ok, retry)
		}
	}
	ok, retry := b.Allow(base.Add(10 * time.Millisecond))
	if ok || retry <= 0 {
		t.Fatalf("after burst: ok=%v retry=%v, want denied with retry > 0", ok, retry)
	}
	if retry < 800*time.Millisecond || retry > 1100*time.Millisecond {
		t.Fatalf("retry = %v, want ~990ms", retry)
	}
	ok, _ = b.Allow(base.Add(500 * time.Millisecond))
	if ok {
		t.Fatal("allowed before enough refill")
	}
	ok, _ = b.Allow(base.Add(1100 * time.Millisecond))
	if !ok {
		t.Fatal("should allow after refill")
	}
}

func TestBucketContinuousRefillCapsAtBurst(t *testing.T) {
	base := time.Now()
	b := NewBucket(20, 5) // 0.333... token/sec
	for i := 0; i < 5; i++ {
		if ok, _ := b.Allow(base); !ok {
			t.Fatalf("burst allow %d failed", i)
		}
	}
	ok, retry := b.Allow(base)
	if ok {
		t.Fatal("expected denied after burst")
	}
	// refill 3s -> 1 token at 20/min.
	if retry < 3*time.Second-time.Millisecond || retry > 3*time.Second+time.Millisecond {
		t.Fatalf("retry = %v, want ~3s", retry)
	}
	ok, _ = b.Allow(base.Add(3 * time.Second))
	if !ok {
		t.Fatal("expected allow after 3s refill")
	}
	// refill much longer should cap at burst.
	later := base.Add(time.Hour)
	for i := 0; i < 5; i++ {
		if ok, _ := b.Allow(later); !ok {
			t.Fatalf("capped burst allow %d failed", i)
		}
	}
	if ok, _ := b.Allow(later); ok {
		t.Fatal("expected denial after capped burst drained")
	}
}

func TestBucketZeroOrNegativeRate(t *testing.T) {
	now := time.Now()
	b := NewBucket(0, 1)
	if ok, _ := b.Allow(now); !ok {
		t.Fatal("initial token should be allowed")
	}
	if ok, _ := b.Allow(now.Add(time.Hour)); ok {
		t.Fatal("zero rate should not refill")
	}
}
