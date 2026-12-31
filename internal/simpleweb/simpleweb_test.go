package simpleweb_test

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"atrium/internal/simpleweb"
)

// embeddedFiles maps each asset file to the exported getter that must return
// its exact on-disk bytes.
func embeddedFiles() map[string][]byte {
	return map[string][]byte{
		"index.html":     simpleweb.Index(),
		"app.js":         simpleweb.AppJS(),
		"app.css":        simpleweb.AppCSS(),
		"app-font.woff2": simpleweb.AppFont(),
		"app-mermaid.js": simpleweb.AppMermaid(),
	}
}

func TestEmbeddedAssetsNonEmpty(t *testing.T) {
	for name, got := range embeddedFiles() {
		if len(got) == 0 {
			t.Errorf("%s: embedded asset is empty", name)
		}
	}
}

func TestEmbeddedAssetsMatchFilesOnDisk(t *testing.T) {
	for name, got := range embeddedFiles() {
		want, err := os.ReadFile(filepath.Join(".", name))
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if string(got) != string(want) {
			t.Errorf("%s: embedded bytes differ from file on disk", name)
		}
	}
}

func TestIndexHTMLShell(t *testing.T) {
	html := string(simpleweb.Index())
	for _, sub := range []string{
		"<meta charset=\"utf-8\">",
		"<link rel=\"icon\" href=\"data:image/svg+xml,",
		"font-family%3D%27monospace%27",
		"%3EA%3C%2Ftext%3E",
		"<link rel=\"stylesheet\" href=\"app.css\">",
		"<script src=\"app.js\" defer></script>",
		"<main class=\"join-main\">",
		"id=\"join-form\"",
		"id=\"name-input\"",
		"id=\"join-btn\"",
		"Join chat",
		"id=\"feed\"",
		"id=\"chat-form\"",
		"id=\"chat-input\"",
		"role=\"combobox\"",
		"aria-haspopup=\"listbox\"",
		"aria-controls=\"mention-menu\"",
		"id=\"send-btn\"",
		"id=\"members-list\"",
		"id=\"members-title\"",
		"id=\"room-name\"",
		"id=\"room-id\"",
		"id=\"conn-status\"",
		"id=\"member-count\"",
		"id=\"leave-btn\"",
		"id=\"reply-bar\"",
		"id=\"reply-cancel\"",
		"id=\"mention-menu\"",
		"id=\"typing-indicator\"",
		"id=\"mention-badge\"",
		"data-theme-toggle",
		"role=\"status\"",
		"id=\"diagram-modal\"",
		"aria-labelledby=\"diagram-modal-title\"",
		"id=\"diagram-modal-title\"",
		"id=\"diagram-toolbar\"",
		"id=\"diagram-zoom-out\"",
		"id=\"diagram-zoom-in\"",
		"id=\"diagram-zoom-reset\"",
		"id=\"diagram-source-toggle\"",
		"id=\"diagram-close\"",
		"id=\"diagram-modal-source\"",
		"class=\"diagram-source-modal\"",
		"aria-label=\"Mermaid source\"",
		"role=\"region\"",
		"id=\"diagram-zoom\"",
		"max 16384 bytes",
		"id=\"input-hint\"",
		"class=\"hint-desktop\"",
		"class=\"hint-mobile\"",
		"@ mention · Enter to send · Markdown · files ≤ 5 MiB",
		"maxlength=\"16384\"",
		"id=\"attach-btn\"",
		"id=\"file-input\"",
		"id=\"file-chip\"",
		"id=\"file-name\"",
		"id=\"file-size\"",
		"id=\"file-clear\"",
		"id=\"keep-btn\"",
		"id=\"keep-label\"",
		"id=\"keep-modal\"",
		"id=\"keep-form\"",
		"id=\"keep-modal-title\"",
		"id=\"keep-name\"",
		"id=\"keep-name-hint\"",
		"id=\"keep-error\"",
		"id=\"keep-cancel\"",
		"id=\"keep-submit\"",
		"Keep this chat",
		"id=\"unkeep-modal\"",
		"id=\"unkeep-modal-title\"",
		"Stop keeping this chat?",
		"id=\"unkeep-error\"",
		"id=\"unkeep-cancel\"",
		"id=\"unkeep-confirm\"",
		"id=\"delete-modal\"",
		"id=\"delete-modal-title\"",
		"Delete this message?",
		"id=\"delete-error\"",
		"id=\"delete-cancel\"",
		"id=\"delete-confirm\"",
		"class=\"danger\"",
		"This message and its attachment will no longer be visible.",
		"role=\"alert\"",
		"aria-modal=\"true\"",
		"permanent copy will be deleted",
	} {
		if !strings.Contains(html, sub) {
			t.Errorf("index.html: missing %q", sub)
		}
	}
}

func TestAppJSRequiredStrings(t *testing.T) {
	js := string(simpleweb.AppJS())
	for _, sub := range []string{
		"/api/v1/auth/session",
		"/api/v1/join",
		"/api/v1/messages?limit=200",
		"/api/v1/ws",
		"/api/v1/leave",
		"/api/v1/participants/",
		"/api/v1/participants",
		"/api/v1/heartbeat",
		"heartbeat",
		"ack",
		"typing",
		"typing-indicator",
		"mention-badge",
		"mention-me",
		"suggestions",
		"last_read_seq",
		"read by",
		"Reply to this message",
		"/claim",
		"Claim",
		"owned by ",
		"member-owner",
		`ev.type === "member"`,
		`ev.type === "owner"`,
		"departed",
		"inviteToken",
		"X-CSRF-Token",
		"csrf_token",
		"WebSocket",
		"fetch(",
		"history.replaceState",
		"location.hash",
		"kick-btn",
		"confirm(",
		"textContent",
		"client_id",
		"from_kind",
		"reply_to",
		"setReplyTo",
		"reply-quote",
		"jumpToMessage",
		"mention-menu",
		"selectMention",
		"appendBodyWithMentions",
		"data-mid",
		"msg-flash",
		"atrium_theme",
		"data-theme-toggle",
		"prefers-reduced-motion",
		"historyError",
		"/app-mermaid.js",
		"mermaid-block",
		"diagram-modal",
		"diagram-modal-source",
		"diagram-source-toggle",
		"diagram-close",
		"diagram-zoom-in",
		"diagram-zoom-out",
		"diagram-zoom-reset",
		"data-diagram-index",
		"modalTrigger",
		"securityLevel",
		"DOMParser",
		"parseMermaidSegments",
		"aria-activedescendant",
		"mention-option-",
		"Attachment: ",
		"TextEncoder",
		"16384",
		"retry-btn",
		"Leave failed",
		"ownerAuthoritative",
		"MAX_CLIENT_IDS",
		"/api/v1/keep",
		`ev.type === "keep"`,
		"kept_as",
		"keep-btn",
		"keep-modal",
		"unkeep-modal",
		"keepDialog",
		"renderKeep",
		"Keep this chat permanently",
		"Stop keeping this chat",
		"message_update",
		"isOwnMessage",
		"editingId",
		"confirmDelete",
		"startEdit",
		"submitEdit",
		"edit-form",
		"edit-input",
		"edit-btn",
		"delete-btn",
		"delete-modal",
		"msg-edited",
		"msg-deleted",
		"This message was deleted",
		"Edit message",
		"Delete message",
	} {
		if !strings.Contains(js, sub) {
			t.Errorf("app.js: missing %q", sub)
		}
	}
}

func TestExactlyOneReplaceState(t *testing.T) {
	if n := strings.Count(string(simpleweb.AppJS()), "history.replaceState"); n != 1 {
		t.Errorf("app.js: history.replaceState count = %d, want exactly 1", n)
	}
	extra := string(simpleweb.Index()) + string(simpleweb.AppCSS())
	if strings.Contains(extra, "history.replaceState") {
		t.Errorf("index.html/app.css must not call history.replaceState")
	}
}

func TestNoForbiddenPatterns(t *testing.T) {
	all := string(simpleweb.Index()) + string(simpleweb.AppJS()) + string(simpleweb.AppCSS())
	for _, sub := range []string{
		"localStorage",
		"sessionStorage",
		"document.write",
		"innerHTML",
		"insertAdjacentHTML",
		"eval(",
		"new Function",
		"onclick",
		"onload=",
		"onerror=",
		"onsubmit=",
	} {
		if strings.Contains(all, sub) {
			t.Errorf("assets: forbidden pattern %q found", sub)
		}
	}
	// Inline event handler attributes anywhere in the markup.
	inline := regexp.MustCompile(`(?i)\son(click|load|input|submit|error|change|keydown|keyup|mouseover|focus|blur)\s*=`)
	if inline.MatchString(all) {
		t.Errorf("assets: inline event handler attribute found")
	}
}

func TestChatUIAssetsNoForbiddenCopy(t *testing.T) {
	all := string(simpleweb.Index()) + string(simpleweb.AppJS()) + string(simpleweb.AppCSS())
	if strings.Contains(all, "\u2014") {
		t.Errorf("chat UI assets must not contain em dash (U+2014)")
	}
	if strings.Contains(string(simpleweb.AppJS()), "\U0001F4CE") {
		t.Errorf("app.js must not use decorative paperclip emoji")
	}
}

func TestNoThirdPartyCDN(t *testing.T) {
	html := string(simpleweb.Index())
	if strings.Contains(html, "http://") || strings.Contains(html, "https://") {
		t.Errorf("index.html: absolute URL found (CDN links are not allowed)")
	}
	all := string(simpleweb.Index()) + string(simpleweb.AppJS()) + string(simpleweb.AppCSS())
	for _, sub := range []string{"unpkg", "jsdelivr", "cdnjs", "cdn.", "googleapis", "<link href=\"http"} {
		if strings.Contains(all, sub) {
			t.Errorf("assets: third-party reference %q found", sub)
		}
	}
}

func TestAppCSSLayoutAndTheme(t *testing.T) {
	css := string(simpleweb.AppCSS())
	for _, sub := range []string{
		"prefers-color-scheme",
		"data-theme=\"dark\"",
		"--link: #1550c8",
		"--line-strong: #6c6f85",
		"--mention-bg: #363a4f",
		"--danger: #b00b30",
		".table-scroll-hint { display: none; margin: 0 0 4px; font-size: 0.72rem; color: var(--text); }",
		".mermaid-loading { margin: 0; padding: 10px; color: var(--text);",
		"#eff1f5",
		"#24273a",
		"FiraCode Nerd Font",
		"@font-face",
		"/app-font.woff2",
		".icon",
		"prefers-reduced-motion",
		"var(--",
		"@media",
		".msg",
		".notice",
		".member",
		".kick-btn",
		"#members-panel",
		"#feed",
		"#topbar",
		".typing-indicator",
		".mention-badge",
		".mention-me",
		".read-by",
		".mermaid-block",
		".mermaid-fallback",
		".msg-body p",
		".msg-body .md-heading",
		".msg-body .md-h1",
		".msg-body ul",
		".msg-body ol",
		".msg-body blockquote",
		".msg-body code",
		".msg-body pre",
		".msg-body a",
		"color: var(--link)",
		".msg-body hr",
		".attachment",
		".attachment-name",
		".attachment-download",
		"height: 100vh",
		"overflow-y: auto",
		"body.members-hidden #layout",
		"body.members-hidden #members-panel",
		"min-width: 901px",
		".table-wrap",
		".table-scroll-hint",
		".msg-body table",
		".msg-body th",
		".msg-body td",
		".diagram-overlay",
		".diagram-toolbar",
		".diagram-source-modal",
		".diagram-zoom",
		".hint-mobile",
		"min-width: 44px",
		"min-height: 44px",
		"font-size: 16px",
		":focus-visible",
		".keep-btn",
		".keep-btn.kept",
		".keep-btn .keep-label",
		".keep-overlay",
		".keep-card",
		".keep-error",
		"button.danger",
		".msg-action",
		".msg-edited",
		".msg-deleted",
		".msg-body-deleted",
		".msg-tombstone",
		".edit-form",
		".edit-input",
		".edit-error",
		".edit-actions",
		":focus-within",
		".delete-btn:hover",
	} {
		if !strings.Contains(css, sub) {
			t.Errorf("app.css: missing %q", sub)
		}
	}
}
